package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type TokenRepo struct{ db *sql.DB }

func NewTokenRepo(db *sql.DB) *TokenRepo { return &TokenRepo{db: db} }

func (r *TokenRepo) CreateRefreshToken(ctx context.Context, userID int64, tokenHash string, expiresAt time.Time) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO refresh_tokens (user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		userID, tokenHash, expiresAt.UTC().Format(timeLayout), nowUTC())
	return err
}

// GetRefreshToken 返回 token 归属与状态；不存在返回 ErrNotFound。
func (r *TokenRepo) GetRefreshToken(ctx context.Context, tokenHash string) (userID int64, expiresAt time.Time, revoked bool, err error) {
	var expStr string
	var revokedInt int
	err = r.db.QueryRowContext(ctx,
		`SELECT user_id, expires_at, revoked FROM refresh_tokens WHERE token_hash = ?`,
		tokenHash).Scan(&userID, &expStr, &revokedInt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, false, ErrNotFound
	}
	if err != nil {
		return 0, time.Time{}, false, err
	}
	exp, err := parseDBTime(expStr)
	if err != nil {
		return 0, time.Time{}, false, err
	}
	return userID, exp, revokedInt != 0, nil
}

func (r *TokenRepo) RevokeRefreshToken(ctx context.Context, tokenHash string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE refresh_tokens SET revoked = 1 WHERE token_hash = ?`, tokenHash)
	return err
}
