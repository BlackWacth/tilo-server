// Package word 词典查询接口：词条详情与 lemma 归一查询。
// 契约见 docs/API.md，错误码见 docs/ERROR_CODES.md（20xxx）。
package word

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/BlackWacth/tilo-server/internal/api"
	"github.com/BlackWacth/tilo-server/internal/errs"
	"github.com/BlackWacth/tilo-server/internal/store"
)

type Handler struct{ db *sql.DB }

func NewHandler(db *sql.DB) *Handler { return &Handler{db: db} }

type sense struct {
	Pos string `json:"pos"`
	Zh  string `json:"zh"`
	En  string `json:"en"`
}

// Word 词条。senses/collocations/family 在库里存 JSON 文本，响应时解析。
type Word struct {
	ID           string   `json:"id"`
	W            string   `json:"w"`
	UkIpa        string   `json:"uk_ipa"`
	UsIpa        string   `json:"us_ipa"`
	Senses       []sense  `json:"senses"`
	Collocations []string `json:"collocations"`
	Family       []string `json:"family"`
	Tip          string   `json:"tip"`
	Cefr         string   `json:"cefr"`
	Topic        string   `json:"topic"`
}

type example struct {
	En       string `json:"en"`
	Zh       string `json:"zh"`
	AudioRef string `json:"audio_ref"`
}

// wordDetail 顶层平铺词条字段 + examples（对应 API.md §3.1 data 结构）。
type wordDetail struct {
	Word
	Examples []example `json:"examples"`
}

const wordCols = "id, w, uk_ipa, us_ipa, senses_json, collocations_json, family_json, tip, cefr, topic"

// normalizeInput 归一查询词：小写 + 剥首尾标点/符号。
// ETL 索引 token 均无标点，客户端点词拿到的是带标点的原文（如 "Borrowed,"）。
func normalizeInput(s string) string {
	return strings.ToLower(strings.TrimFunc(strings.TrimSpace(s), func(r rune) bool {
		return unicode.IsPunct(r) || unicode.IsSymbol(r)
	}))
}

// getByID 按 id（小写原形）取词条；不存在返回 store.ErrNotFound。
func (h *Handler) getByID(id string) (*Word, error) {
	var wd Word
	// JSON 列必须 Scan 进 string（modernc 驱动返回 string，json.RawMessage 不支持）。
	var sensesRaw, colRaw, famRaw string
	err := h.db.QueryRow(
		"SELECT "+wordCols+" FROM words WHERE id = ?", id,
	).Scan(&wd.ID, &wd.W, &wd.UkIpa, &wd.UsIpa, &sensesRaw, &colRaw, &famRaw, &wd.Tip, &wd.Cefr, &wd.Topic)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("scan word %q: %w", id, err)
	}
	wd.Senses = []sense{}
	wd.Collocations = []string{}
	wd.Family = []string{}
	_ = json.Unmarshal([]byte(sensesRaw), &wd.Senses)
	_ = json.Unmarshal([]byte(colRaw), &wd.Collocations)
	_ = json.Unmarshal([]byte(famRaw), &wd.Family)
	return &wd, nil
}

func (h *Handler) examples(wordID string) ([]example, error) {
	rows, err := h.db.Query(
		`SELECT en, zh, audio_ref FROM sentences WHERE source_word_id = ? ORDER BY id ASC`, wordID)
	if err != nil {
		return nil, fmt.Errorf("query examples for %q: %w", wordID, err)
	}
	defer rows.Close()
	out := []example{}
	for rows.Next() {
		var e example
		if err := rows.Scan(&e.En, &e.Zh, &e.AudioRef); err != nil {
			return nil, fmt.Errorf("scan example for %q: %w", wordID, err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Get GET /api/v1/words/{id} — 词条详情 + 例句列表。
// 未分类错误包成非 AppError 传给 WriteError：对外仍是 50000 信封，但日志保留根因。
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	id := normalizeInput(r.PathValue("id"))
	if id == "" {
		api.WriteError(w, errs.ErrWordNotFound)
		return
	}
	wd, err := h.getByID(id)
	if errors.Is(err, store.ErrNotFound) {
		api.WriteError(w, errs.ErrWordNotFound)
		return
	}
	if err != nil {
		api.WriteError(w, fmt.Errorf("get word %q: %w", id, err))
		return
	}
	exs, err := h.examples(wd.ID)
	if err != nil {
		api.WriteError(w, fmt.Errorf("examples for %q: %w", id, err))
		return
	}
	api.WriteOK(w, http.StatusOK, wordDetail{Word: *wd, Examples: exs})
}

// Lookup GET /api/v1/lookup?text=... — 句中点词查询。
// exact=true：词表精确命中；false：lemma 还原命中；未收录：20002（客户端走内置虚词词典兜底）。
func (h *Handler) Lookup(w http.ResponseWriter, r *http.Request) {
	text := normalizeInput(r.URL.Query().Get("text"))
	if text == "" {
		api.WriteError(w, errs.ErrInvalidQuery)
		return
	}
	wd, err := h.getByID(text)
	if err == nil {
		api.WriteOK(w, http.StatusOK, map[string]any{"exact": true, "word": wd})
		return
	}
	if !errors.Is(err, store.ErrNotFound) {
		api.WriteError(w, fmt.Errorf("lookup word %q: %w", text, err))
		return
	}
	var wordID string
	err = h.db.QueryRow(`SELECT word_id FROM lemma_index WHERE surface = ?`, text).Scan(&wordID)
	if errors.Is(err, sql.ErrNoRows) {
		api.WriteError(w, errs.ErrNotInDict)
		return
	}
	if err != nil {
		api.WriteError(w, fmt.Errorf("lookup lemma %q: %w", text, err))
		return
	}
	wd, err = h.getByID(wordID)
	if err != nil {
		api.WriteError(w, fmt.Errorf("lookup target %q: %w", wordID, err))
		return
	}
	api.WriteOK(w, http.StatusOK, map[string]any{"exact": false, "word": wd})
}
