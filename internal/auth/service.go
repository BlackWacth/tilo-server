// Package auth 注册/登录/JWT/refresh token 轮转。
// 设计见 docs/DESIGN_M1.md，错误码见 docs/ERROR_CODES.md。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/BlackWacth/tilo-server/internal/errs"
	"github.com/BlackWacth/tilo-server/internal/store"
)

const (
	accessTTL  = 15 * time.Minute
	refreshTTL = 30 * 24 * time.Hour
	bcryptCost = 12
)

// username：3-32 位，字母/数字/下划线；password：8-16 位（产品要求）。
var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,32}$`)

type Tokens struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
}

// UserRepository 与 TokenRepository 由 internal/store 实现。
type UserRepo interface {
	CreateUser(ctx context.Context, username, passwordHash string) (store.User, error)
	GetByUsername(ctx context.Context, username string) (store.User, string, error)
}

type TokenRepo interface {
	CreateRefreshToken(ctx context.Context, userID int64, tokenHash string, expiresAt time.Time) error
	GetRefreshToken(ctx context.Context, tokenHash string) (userID int64, expiresAt time.Time, revoked bool, err error)
	RevokeRefreshToken(ctx context.Context, tokenHash string) error
}

type Service struct {
	users  UserRepo
	tokens TokenRepo
	secret []byte
}

func NewService(users UserRepo, tokens TokenRepo, secret []byte) *Service {
	return &Service{users: users, tokens: tokens, secret: secret}
}

func validateCredentials(username, password string) *errs.AppError {
	var fields []errs.FieldError
	if !usernameRe.MatchString(username) {
		fields = append(fields, errs.FieldError{Field: "username", Message: "must be 3-32 characters: letters, digits or underscore"})
	}
	if l := len(password); l < 8 || l > 16 {
		fields = append(fields, errs.FieldError{Field: "password", Message: "must be 8-16 characters"})
	}
	if len(fields) > 0 {
		return errs.ErrValidation.WithDetails(fields)
	}
	return nil
}

// Register 注册并直接返回 token（省一次登录请求）。
func (s *Service) Register(ctx context.Context, username, password string) (store.User, Tokens, error) {
	if verr := validateCredentials(username, password); verr != nil {
		return store.User{}, Tokens{}, verr
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return store.User{}, Tokens{}, err
	}
	user, err := s.users.CreateUser(ctx, username, string(hash))
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			return store.User{}, Tokens{}, errs.ErrUsernameTaken
		}
		return store.User{}, Tokens{}, err
	}
	tokens, err := s.issueTokens(ctx, user.ID)
	if err != nil {
		return store.User{}, Tokens{}, err
	}
	return user, tokens, nil
}

// Login 登录失败统一返回 ErrInvalidCredentials，不区分「用户不存在 / 密码错误」。
func (s *Service) Login(ctx context.Context, username, password string) (store.User, Tokens, error) {
	if username == "" || password == "" {
		return store.User{}, Tokens{}, errs.ErrBadRequest
	}
	user, hash, err := s.users.GetByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.User{}, Tokens{}, errs.ErrInvalidCredentials
		}
		return store.User{}, Tokens{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return store.User{}, Tokens{}, errs.ErrInvalidCredentials
	}
	tokens, err := s.issueTokens(ctx, user.ID)
	if err != nil {
		return store.User{}, Tokens{}, err
	}
	return user, tokens, nil
}

// Refresh 校验并轮转 refresh token：旧 token 立即作废，签发全新一对。
func (s *Service) Refresh(ctx context.Context, raw string) (Tokens, error) {
	if raw == "" {
		return Tokens{}, errs.ErrBadRequest
	}
	hash := hashToken(raw)
	userID, expiresAt, revoked, err := s.tokens.GetRefreshToken(ctx, hash)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Tokens{}, errs.ErrTokenInvalid
		}
		return Tokens{}, err
	}
	if revoked {
		return Tokens{}, errs.ErrRefreshRevoked
	}
	if time.Now().After(expiresAt) {
		return Tokens{}, errs.ErrTokenExpired
	}
	if err := s.tokens.RevokeRefreshToken(ctx, hash); err != nil {
		return Tokens{}, err
	}
	return s.issueTokens(ctx, userID)
}

// Logout 幂等：token 不存在也返回成功。
func (s *Service) Logout(ctx context.Context, raw string) error {
	if raw == "" {
		return errs.ErrBadRequest
	}
	return s.tokens.RevokeRefreshToken(ctx, hashToken(raw))
}

func (s *Service) issueTokens(ctx context.Context, userID int64) (Tokens, error) {
	now := time.Now()
	access, err := s.signAccess(userID, now)
	if err != nil {
		return Tokens{}, err
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Tokens{}, err
	}
	refresh := hex.EncodeToString(raw)
	if err := s.tokens.CreateRefreshToken(ctx, userID, hashToken(refresh), now.Add(refreshTTL)); err != nil {
		return Tokens{}, err
	}
	return Tokens{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int64(accessTTL.Seconds()),
		RefreshToken: refresh,
	}, nil
}

// 数据库存 refresh token 的 SHA-256，明文只在签发响应里出现一次。
func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

