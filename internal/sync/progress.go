// Package sync 学情同步接口：进度快照的批量推送与增量拉取（M4）。
// 设计见 docs/DESIGN_M4.md，契约见 docs/API.md §5，错误码 30xxx。
// 服务端只做裁决（按条 LWW）与记账（每用户单调 rev），不解析 fsrs_state/read_scores 内部结构。
package sync

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/errs"
)

type Handler struct{ db *sql.DB }

func NewHandler(db *sql.DB) *Handler { return &Handler{db: db} }

const (
	maxItems       = 200     // 单次推送条目上限
	maxBlobBytes   = 4 << 10 // fsrs_state / read_scores 单个 JSON 序列化后上限 4KB
	defaultPullLim = 200     // 拉取默认 limit
	maxPullLimit   = 500     // 拉取 limit 上限
)

// clockSkew 允许的客户端时钟超前量（DESIGN_M4 §4.2：超前 >5min 拒绝）
const clockSkew = 5 * time.Minute

// 条目类型白名单：word（FSRS 卡片 + 发音统计）、sentence（跟读记录）
// 注：sentence 的 item_id 是客户端算的内容指纹（sha256(en)[:16]），服务端只做字符校验。
var allowedTypes = map[string]bool{"word": true, "sentence": true}

// item_id 形如 library / 9f2c1a7be3d04c55
var itemIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// progressItem 是条目终态快照（push 响应里的 item 与 pull 的 items 共用）。
type progressItem struct {
	ItemType   string          `json:"item_type"`
	ItemID     string          `json:"item_id"`
	FsrsState  json.RawMessage `json:"fsrs_state"`
	ReadScores json.RawMessage `json:"read_scores"`
	Deleted    bool            `json:"deleted"`
	UpdatedAt  string          `json:"updated_at"`
	Rev        int64           `json:"rev"`
}

type pushItem struct {
	ItemType   string          `json:"item_type"`
	ItemID     string          `json:"item_id"`
	FsrsState  json.RawMessage `json:"fsrs_state"`
	ReadScores json.RawMessage `json:"read_scores"`
	Deleted    json.RawMessage `json:"deleted"`
	UpdatedAt  string          `json:"updated_at"`
}

type pushRequest struct {
	Items []pushItem `json:"items"`
}

type pushResult struct {
	ItemType  string        `json:"item_type"`
	ItemID    string        `json:"item_id"`
	Status    string        `json:"status"` // applied | stale
	Rev       int64         `json:"rev"`
	UpdatedAt string        `json:"updated_at"`
	Item      *progressItem `json:"item,omitempty"` // 仅 stale：服务端当前行，客户端直接落盘
}

// syncFieldError 条目级校验错误（details 数组元素）。
type syncFieldError struct {
	Index   int    `json:"index"`
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Push POST /api/v1/sync/progress — 批量推送变更（幂等，逐条 LWW 裁决）。
func (h *Handler) Push(w http.ResponseWriter, r *http.Request) {
	userID, ok := api.UserIDFromContext(r.Context())
	if !ok {
		api.WriteError(w, errs.ErrTokenInvalid)
		return
	}
	var req pushRequest
	if !api.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Items) == 0 || len(req.Items) > maxItems {
		api.WriteError(w, errs.ErrSyncBatchTooLarge)
		return
	}

	now := time.Now().UTC()
	// 1) 全部条目先校验（收集所有错误一次性返回 details）
	var fieldErrs []syncFieldError
	parsed := make([]pushParsed, len(req.Items))
	for i, it := range req.Items {
		p, errsOfItem := parsePushItem(i, it, now)
		if len(errsOfItem) > 0 {
			fieldErrs = append(fieldErrs, errsOfItem...)
			continue
		}
		parsed[i] = p
	}
	if len(fieldErrs) > 0 {
		api.WriteError(w, errs.ErrSyncItemInvalid.WithDetails(fieldErrs))
		return
	}

	// 2) 单事务内逐条裁决（SQLite 单连接；rev 在事务内单调分配）
	tx, err := h.db.Begin()
	if err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	defer tx.Rollback()

	var maxRev int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(rev), 0) FROM progress WHERE user_id = ?`, userID).Scan(&maxRev); err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}

	results := make([]pushResult, 0, len(parsed))
	for _, p := range parsed {
		var stored progressItem
		var storedFsrs, storedScores string
		var storedDeleted int
		err := tx.QueryRow(`SELECT item_type, item_id, fsrs_state, read_scores, deleted, updated_at, rev
			FROM progress WHERE user_id = ? AND item_type = ? AND item_id = ?`,
			userID, p.ItemType, p.ItemID).Scan(
			&stored.ItemType, &stored.ItemID, &storedFsrs, &storedScores, &storedDeleted, &stored.UpdatedAt, &stored.Rev)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			// 新行
			fsrs, scores := p.fsrsOr("{}"), p.scoresOr("{}")
			deleted := 0
			if p.hasDeleted && p.deleted {
				deleted = 1
			}
			maxRev++
			if _, err := tx.Exec(`INSERT INTO progress
				(user_id, item_type, item_id, fsrs_state, read_scores, deleted, updated_at, rev)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				userID, p.ItemType, p.ItemID, fsrs, scores, deleted, p.UpdatedAt, maxRev); err != nil {
				api.WriteError(w, errs.ErrInternal)
				return
			}
			results = append(results, pushResult{
				ItemType: p.ItemType, ItemID: p.ItemID, Status: "applied", Rev: maxRev, UpdatedAt: p.UpdatedAt,
			})
		case err != nil:
			api.WriteError(w, errs.ErrInternal)
			return
		default:
			stored.FsrsState = json.RawMessage(storedFsrs)
			stored.ReadScores = json.RawMessage(storedScores)
			stored.Deleted = storedDeleted != 0
			cmp := compareUpdatedAt(p.UpdatedAt, stored.UpdatedAt)
			// 生效值：缺省字段保持服务端现值（部分更新外壳）
			effFsrs, effScores, effDeleted := p.fsrsOr(storedFsrs), p.scoresOr(storedScores), p.deletedOr(stored.Deleted)
			switch {
			case cmp > 0:
				// 新状态胜出：覆盖并分配新 rev
				deleted := 0
				if effDeleted {
					deleted = 1
				}
				maxRev++
				if _, err := tx.Exec(`UPDATE progress SET fsrs_state = ?, read_scores = ?, deleted = ?, updated_at = ?, rev = ?
					WHERE user_id = ? AND item_type = ? AND item_id = ?`,
					effFsrs, effScores, deleted, p.UpdatedAt, maxRev, userID, p.ItemType, p.ItemID); err != nil {
					api.WriteError(w, errs.ErrInternal)
					return
				}
				results = append(results, pushResult{
					ItemType: p.ItemType, ItemID: p.ItemID, Status: "applied", Rev: maxRev, UpdatedAt: p.UpdatedAt,
				})
			case cmp == 0 && effFsrs == storedFsrs && effScores == storedScores && effDeleted == stored.Deleted:
				// 时间戳与内容都相同：幂等 no-op，不分配新 rev
				results = append(results, pushResult{
					ItemType: p.ItemType, ItemID: p.ItemID, Status: "applied", Rev: stored.Rev, UpdatedAt: stored.UpdatedAt,
				})
			default:
				// 输方（时间戳更旧，或时间戳相同但内容不同）：不改库，回传服务端当前行
				cp := stored
				results = append(results, pushResult{
					ItemType: p.ItemType, ItemID: p.ItemID, Status: "stale", Rev: cp.Rev, UpdatedAt: cp.UpdatedAt, Item: &cp,
				})
			}
		}
	}

	if err := tx.Commit(); err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	api.WriteOK(w, http.StatusOK, map[string]any{
		"results":     results,
		"server_time": now.Format(time.RFC3339),
	})
}

// Pull GET /api/v1/sync/progress?since=<rev>&limit= — 增量拉取（rev 游标分页，含 tombstone）。
func (h *Handler) Pull(w http.ResponseWriter, r *http.Request) {
	userID, ok := api.UserIDFromContext(r.Context())
	if !ok {
		api.WriteError(w, errs.ErrTokenInvalid)
		return
	}
	q := r.URL.Query()
	since := int64(0)
	if raw := strings.TrimSpace(q.Get("since")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			api.WriteError(w, errs.ErrSyncCursor)
			return
		}
		since = v
	}
	limit := defaultPullLim
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > maxPullLimit {
			api.WriteError(w, errs.ErrSyncCursor)
			return
		}
		limit = v
	}

	rows, err := h.db.Query(`SELECT item_type, item_id, fsrs_state, read_scores, deleted, updated_at, rev
		FROM progress WHERE user_id = ? AND rev > ? ORDER BY rev ASC LIMIT ?`, userID, since, limit+1)
	if err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	defer rows.Close()

	items := make([]progressItem, 0, limit)
	for rows.Next() {
		var it progressItem
		var fsrs, scores string
		var deleted int
		if err := rows.Scan(&it.ItemType, &it.ItemID, &fsrs, &scores, &deleted, &it.UpdatedAt, &it.Rev); err != nil {
			api.WriteError(w, errs.ErrInternal)
			return
		}
		it.FsrsState = json.RawMessage(fsrs)
		it.ReadScores = json.RawMessage(scores)
		it.Deleted = deleted != 0
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	nextCursor := since
	if len(items) > 0 {
		nextCursor = items[len(items)-1].Rev
	}
	api.WriteOK(w, http.StatusOK, map[string]any{
		"items":       items,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	})
}

// pushParsed 校验通过后的条目（规范化后的外壳值）。
type pushParsed struct {
	ItemType   string
	ItemID     string
	FsrsState  string // 紧凑 JSON；空串表示请求未携带该字段
	ReadScores string
	hasDeleted bool
	deleted    bool
	UpdatedAt  string // 规范化为 UTC RFC3339
}

func (p pushParsed) fsrsOr(fallback string) string {
	if p.FsrsState == "" {
		return fallback
	}
	return p.FsrsState
}

func (p pushParsed) scoresOr(fallback string) string {
	if p.ReadScores == "" {
		return fallback
	}
	return p.ReadScores
}

func (p pushParsed) deletedOr(fallback bool) bool {
	if !p.hasDeleted {
		return fallback
	}
	return p.deleted
}

// parsePushItem 校验单个条目；返回收集到的字段错误。
func parsePushItem(index int, it pushItem, now time.Time) (pushParsed, []syncFieldError) {
	var errsOut []syncFieldError
	add := func(field, msg string) {
		errsOut = append(errsOut, syncFieldError{Index: index, Field: field, Message: msg})
	}
	out := pushParsed{ItemType: it.ItemType, ItemID: it.ItemID}

	if !allowedTypes[it.ItemType] {
		add("item_type", "must be one of: word, sentence")
	}
	if !itemIDRe.MatchString(it.ItemID) {
		add("item_id", "must match ^[A-Za-z0-9_-]{1,64}$")
	}

	// updated_at：必填、RFC3339、超前 >5min 拒绝
	ts, err := time.Parse(time.RFC3339, strings.TrimSpace(it.UpdatedAt))
	if err != nil {
		add("updated_at", "must be RFC3339 (e.g. 2026-12-30T09:11:02Z)")
	} else if ts.After(now.Add(clockSkew)) {
		add("updated_at", "must not be more than 5 minutes in the future")
	} else {
		out.UpdatedAt = ts.UTC().Format(time.RFC3339)
	}

	// fsrs_state / read_scores：可选；提供则必须是 JSON 对象且 ≤4KB
	out.FsrsState = validBlob("fsrs_state", it.FsrsState, add)
	out.ReadScores = validBlob("read_scores", it.ReadScores, add)

	// deleted：可选布尔（用 RawMessage 捕获非布尔值，走 30001 而不是 40000）
	if raw := bytes.TrimSpace(it.Deleted); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
		switch string(raw) {
		case "true":
			out.hasDeleted, out.deleted = true, true
		case "false":
			out.hasDeleted, out.deleted = true, false
		default:
			add("deleted", "must be boolean")
		}
	}

	return out, errsOut
}

// validBlob 校验可选 JSON 对象字段并返回紧凑 JSON（缺省/null 返回空串）。
func validBlob(field string, raw json.RawMessage, add func(field, msg string)) string {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		return ""
	}
	if b[0] != '{' {
		add(field, "must be a JSON object up to 4KB")
		return ""
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil || buf.Len() > maxBlobBytes {
		add(field, "must be a JSON object up to 4KB")
		return ""
	}
	return buf.String()
}

// compareUpdatedAt 比较两个 RFC3339 时间字符串（均来自服务端规范化的秒级 UTC 值）。
func compareUpdatedAt(a, b string) int {
	sa, errA := time.Parse(time.RFC3339, a)
	sb, errB := time.Parse(time.RFC3339, b)
	if errA != nil || errB != nil {
		return strings.Compare(a, b)
	}
	switch {
	case sa.After(sb):
		return 1
	case sa.Before(sb):
		return -1
	default:
		return 0
	}
}
