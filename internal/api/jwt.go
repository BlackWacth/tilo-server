package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/BlackWacth/tilo-server/internal/errs"
)

type ctxKey int

const userIDKey ctxKey = 0

// UserIDFromContext 取 JWT 中间件注入的用户 ID；未经过中间件的请求不存在该值。
func UserIDFromContext(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(userIDKey).(int64)
	return id, ok
}

// JWTMiddleware 校验 Authorization: Bearer <JWT>（仅 HS256），把 sub（用户 ID）注入 context。
// 失败统一 401 信封：过期 10005，其他（缺失/格式/签名）10004；客户端按 API.md 既定策略刷新重试。
func JWTMiddleware(secret []byte, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		raw := r.Header.Get("Authorization")
		if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
			WriteError(w, errs.ErrTokenInvalid)
			return
		}
		token, err := jwt.Parse(strings.TrimSpace(raw[len(prefix):]),
			func(t *jwt.Token) (any, error) { return secret, nil },
			jwt.WithValidMethods([]string{"HS256"}))
		if err != nil {
			if errors.Is(err, jwt.ErrTokenExpired) {
				WriteError(w, errs.ErrTokenExpired)
			} else {
				WriteError(w, errs.ErrTokenInvalid)
			}
			return
		}
		claims, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			WriteError(w, errs.ErrTokenInvalid)
			return
		}
		sub, _ := claims["sub"].(string)
		userID, err := strconv.ParseInt(sub, 10, 64)
		if err != nil {
			WriteError(w, errs.ErrTokenInvalid)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userIDKey, userID)))
	})
}
