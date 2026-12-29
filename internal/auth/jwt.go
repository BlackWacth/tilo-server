package auth

import (
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// signAccess 签发 access token（HS256）。
// claims: sub=用户ID, iat=签发时间, exp=过期时间（accessTTL）。
func (s *Service) signAccess(userID int64, now time.Time) (string, error) {
	claims := jwt.MapClaims{
		"sub": strconv.FormatInt(userID, 10),
		"iat": now.Unix(),
		"exp": now.Add(accessTTL).Unix(),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.secret)
}
