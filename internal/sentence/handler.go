// Package sentence 句子流列表接口：筛选 + 游标分页。
// 契约见 docs/API.md，错误码见 docs/ERROR_CODES.md（20xxx）。
package sentence

import (
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/errs"
)

type Handler struct{ db *sql.DB }

func NewHandler(db *sql.DB) *Handler { return &Handler{db: db} }

type item struct {
	ID           int64  `json:"id"`
	En           string `json:"en"`
	Zh           string `json:"zh"`
	SourceWordID string `json:"source_word_id"`
	Cefr         string `json:"cefr"`
	Topic        string `json:"topic"`
	LenWords     int    `json:"len_words"`
	AudioRef     string `json:"audio_ref"`
}

var allowedCefr = map[string]bool{
	"a1": true, "a2": true, "b1": true, "b2": true, "c1": true, "c2": true,
}

// List GET /api/v1/sentences — 排序固定 id ASC，游标分页（after=上一页最后一条 id）。
// 游标而非 offset：内容表重建时不会跳页/重复。
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var conds []string
	var args []any

	after := int64(0)
	if raw := strings.TrimSpace(q.Get("after")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			api.WriteError(w, errs.ErrInvalidQuery)
			return
		}
		after = v
	}

	if raw := strings.TrimSpace(q.Get("cefr")); raw != "" {
		var ph []string
		for _, p := range strings.Split(raw, ",") {
			p = strings.ToLower(strings.TrimSpace(p))
			if !allowedCefr[p] {
				api.WriteError(w, errs.ErrInvalidQuery)
				return
			}
			ph = append(ph, "?")
			args = append(args, p)
		}
		conds = append(conds, "cefr IN ("+strings.Join(ph, ",")+")")
	}
	if t := strings.TrimSpace(q.Get("topic")); t != "" {
		conds = append(conds, "topic = ?")
		args = append(args, t)
	}
	lenMin, ok := intParam(q, "len_min")
	if !ok {
		api.WriteError(w, errs.ErrInvalidQuery)
		return
	}
	if lenMin != nil {
		conds = append(conds, "len_words >= ?")
		args = append(args, *lenMin)
	}
	lenMax, ok := intParam(q, "len_max")
	if !ok {
		api.WriteError(w, errs.ErrInvalidQuery)
		return
	}
	if lenMax != nil {
		conds = append(conds, "len_words <= ?")
		args = append(args, *lenMax)
	}

	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 100 {
			api.WriteError(w, errs.ErrInvalidQuery)
			return
		}
		limit = v
	}

	conds = append(conds, "id > ?")
	args = append(args, after)

	query := `SELECT id, en, zh, source_word_id, cefr, topic, len_words, audio_ref FROM sentences WHERE ` +
		strings.Join(conds, " AND ") + ` ORDER BY id ASC LIMIT ?`
	args = append(args, limit+1) // 多取一条判断是否还有下一页

	rows, err := h.db.Query(query, args...)
	if err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	defer rows.Close()

	items := make([]item, 0, limit)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.En, &it.Zh, &it.SourceWordID, &it.Cefr, &it.Topic, &it.LenWords, &it.AudioRef); err != nil {
			api.WriteError(w, errs.ErrInternal)
			return
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}

	var next *int64
	if len(items) > limit {
		items = items[:limit]
		next = &items[len(items)-1].ID
	}
	api.WriteOK(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

// intParam 解析可选非负整数参数；缺省返回 (nil, true)，非法返回 (nil, false)。
func intParam(q url.Values, key string) (*int, bool) {
	raw := strings.TrimSpace(q.Get(key))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return nil, false
	}
	return &v, true
}
