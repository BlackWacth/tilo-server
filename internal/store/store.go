// Package store SQLite 访问层。起步用单文件 SQLite，上量后换 PostgreSQL。
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，无 CGO
)

var (
	ErrNotFound  = errors.New("store: not found")
	ErrDuplicate = errors.New("store: duplicate")
)

const timeLayout = time.RFC3339 // 秒级 UTC，如 2026-12-29T08:00:00Z

func nowUTC() string { return time.Now().UTC().Format(timeLayout) }

func IsUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

var migrations = []string{
	`CREATE TABLE IF NOT EXISTS users (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password_hash TEXT NOT NULL,
		created_at    TEXT NOT NULL,
		updated_at    TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS refresh_tokens (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		token_hash TEXT NOT NULL UNIQUE,
		expires_at TEXT NOT NULL,
		revoked    INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_refresh_tokens_user ON refresh_tokens(user_id)`,

	// M2 内容表：由 ETL 填充与重建，与用户数据（users/refresh_tokens）互不影响
	`CREATE TABLE IF NOT EXISTS words (
		id                TEXT PRIMARY KEY,
		w                 TEXT NOT NULL,
		uk_ipa            TEXT NOT NULL DEFAULT '',
		us_ipa            TEXT NOT NULL DEFAULT '',
		senses_json       TEXT NOT NULL DEFAULT '[]',
		collocations_json TEXT NOT NULL DEFAULT '[]',
		family_json       TEXT NOT NULL DEFAULT '[]',
		tip               TEXT NOT NULL DEFAULT '',
		cefr              TEXT NOT NULL DEFAULT '',
		topic             TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS sentences (
		id             INTEGER PRIMARY KEY AUTOINCREMENT,
		en             TEXT NOT NULL UNIQUE,
		zh             TEXT NOT NULL DEFAULT '',
		source_word_id TEXT NOT NULL REFERENCES words(id),
		cefr           TEXT NOT NULL DEFAULT '',
		topic          TEXT NOT NULL DEFAULT '',
		len_words      INTEGER NOT NULL DEFAULT 0,
		audio_ref      TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS idx_sentences_filter ON sentences(cefr, len_words, id)`,
	`CREATE INDEX IF NOT EXISTS idx_sentences_source ON sentences(source_word_id)`,
	`CREATE TABLE IF NOT EXISTS lemma_index (
		surface TEXT PRIMARY KEY,
		word_id TEXT NOT NULL REFERENCES words(id)
	)`,
	// M3 课程表：由 ETL 生成（cefr+topic 分组、句长升序、每课固定句数）
	`CREATE TABLE IF NOT EXISTS lessons (
		id             INTEGER PRIMARY KEY AUTOINCREMENT,
		code           TEXT NOT NULL UNIQUE,
		title          TEXT NOT NULL DEFAULT '',
		cefr           TEXT NOT NULL DEFAULT '',
		topic          TEXT NOT NULL DEFAULT '',
		order_idx      INTEGER NOT NULL DEFAULT 0,
		sentence_count INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS idx_lessons_cefr_order ON lessons(cefr, order_idx)`,

	// M4 进度表：客户端进度终态快照（word/sentence），rev 为每用户单调递增的同步游标
	`CREATE TABLE IF NOT EXISTS progress (
		user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		item_type   TEXT NOT NULL,
		item_id     TEXT NOT NULL,
		fsrs_state  TEXT NOT NULL DEFAULT '{}',
		read_scores TEXT NOT NULL DEFAULT '{}',
		deleted     INTEGER NOT NULL DEFAULT 0,
		updated_at  TEXT NOT NULL,
		rev         INTEGER NOT NULL,
		PRIMARY KEY (user_id, item_type, item_id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_progress_user_rev ON progress(user_id, rev)`,
}

// Open 打开（必要时创建）SQLite 数据库并执行迁移。
func Open(path string) (*sql.DB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite 写并发起步阶段单连接最稳
	db.SetMaxOpenConns(1)
	for i, m := range migrations {
		if _, err := db.Exec(m); err != nil {
			return nil, fmt.Errorf("migration %d: %w", i, err)
		}
	}
	// M3：sentences 加 lesson_id/lesson_order（SQLite 无 ADD COLUMN IF NOT EXISTS，
	// 先查 pragma 再补列，老库平滑迁移）
	cols, err := sentenceColumns(db)
	if err != nil {
		return nil, err
	}
	if _, ok := cols["lesson_id"]; !ok {
		if _, err := db.Exec(`ALTER TABLE sentences ADD COLUMN lesson_id INTEGER`); err != nil {
			return nil, fmt.Errorf("add sentences.lesson_id: %w", err)
		}
	}
	if _, ok := cols["lesson_order"]; !ok {
		if _, err := db.Exec(`ALTER TABLE sentences ADD COLUMN lesson_order INTEGER NOT NULL DEFAULT 0`); err != nil {
			return nil, fmt.Errorf("add sentences.lesson_order: %w", err)
		}
	}
	return db, nil
}

func sentenceColumns(db *sql.DB) (map[string]bool, error) {
	rows, err := db.Query(`pragma table_info(sentences)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// parseDBTime 供各 repo 解析 expires_at 等时间列。
func parseDBTime(s string) (time.Time, error) {
	return time.Parse(timeLayout, s)
}
