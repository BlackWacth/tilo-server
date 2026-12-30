// Package lesson 课程规划接口：课程列表与按课拉取句子。
// 课程由 ETL 生成（docs/DESIGN_M3.md §3），契约见 docs/API.md，错误码 20xxx。
package lesson

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/errs"
)

type Handler struct{ db *sql.DB }

func NewHandler(db *sql.DB) *Handler { return &Handler{db: db} }

var allowedCefr = map[string]bool{
	"a1": true, "a2": true, "b1": true, "b2": true, "c1": true, "c2": true,
}

type item struct {
	Code          string `json:"code"`
	Title         string `json:"title"`
	Cefr          string `json:"cefr"`
	Topic         string `json:"topic"`
	OrderIdx      int64  `json:"order_idx"`
	SentenceCount int    `json:"sentence_count"`
}

// List GET /api/v1/lessons — 课程列表。排序固定 order_idx ASC，
// 游标分页（after=上一页最后一条 order_idx），内容重建时不会跳页。
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cefr := strings.ToLower(strings.TrimSpace(q.Get("cefr")))
	if !allowedCefr[cefr] {
		api.WriteError(w, errs.ErrInvalidQuery)
		return
	}
	after := int64(0)
	if raw := strings.TrimSpace(q.Get("after")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			api.WriteError(w, errs.ErrInvalidQuery)
			return
		}
		after = v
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

	query := `SELECT code, title, cefr, topic, order_idx, sentence_count
		FROM lessons WHERE cefr = ? AND order_idx > ?`
	args := []any{cefr, after}
	if t := strings.TrimSpace(q.Get("topic")); t != "" {
		query += ` AND topic = ?`
		args = append(args, t)
	}
	query += ` ORDER BY order_idx ASC LIMIT ?`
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
		if err := rows.Scan(&it.Code, &it.Title, &it.Cefr, &it.Topic, &it.OrderIdx, &it.SentenceCount); err != nil {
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
		next = &items[len(items)-1].OrderIdx
	}
	api.WriteOK(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

type sentenceItem struct {
	ID           int64  `json:"id"`
	En           string `json:"en"`
	Zh           string `json:"zh"`
	SourceWordID string `json:"source_word_id"`
	Cefr         string `json:"cefr"`
	Topic        string `json:"topic"`
	LenWords     int    `json:"len_words"`
	AudioRef     string `json:"audio_ref"` // 恒空串：例句朗读走端侧 TTS（M3 v0.3）
}

// Sentences GET /api/v1/lessons/{code}/sentences — 按课拉取句子，lesson_order 有序。
// 端侧缓存后可离线复习；下一课按需拉取。
func (h *Handler) Sentences(w http.ResponseWriter, r *http.Request) {
	code := strings.ToLower(strings.TrimSpace(r.PathValue("code")))
	if code == "" {
		api.WriteError(w, errs.ErrResNotFound)
		return
	}
	var lessonID int64
	err := h.db.QueryRow(`SELECT id FROM lessons WHERE code = ?`, code).Scan(&lessonID)
	if errors.Is(err, sql.ErrNoRows) {
		api.WriteError(w, errs.ErrResNotFound)
		return
	}
	if err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	rows, err := h.db.Query(`SELECT id, en, zh, source_word_id, cefr, topic, len_words, audio_ref
		FROM sentences WHERE lesson_id = ? ORDER BY lesson_order ASC`, lessonID)
	if err != nil {
		api.WriteError(w, errs.ErrInternal)
		return
	}
	defer rows.Close()
	items := []sentenceItem{}
	for rows.Next() {
		var it sentenceItem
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
	api.WriteOK(w, http.StatusOK, map[string]any{"lesson": code, "items": items})
}
