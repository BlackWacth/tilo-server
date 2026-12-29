// Package api 提供 HTTP 路由、中间件与统一响应信封。
// 信封格式见 docs/API.md「统一响应信封」。
package api

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/BlackWacth/tilo-server/internal/errs"
)

type envelope struct {
	OK    bool       `json:"ok"`
	Data  any        `json:"data,omitempty"`
	Error *errorBody `json:"error,omitempty"`
}

type errorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, body envelope) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("write response: %v", err)
	}
}

// WriteOK 输出成功信封 {"ok":true,"data":...}。
func WriteOK(w http.ResponseWriter, status int, data any) {
	writeJSON(w, status, envelope{OK: true, Data: data})
}

// WriteError 输出错误信封。业务错误（*errs.AppError）按预定义状态码返回；
// 其他错误一律 500 且不泄漏内部信息。
func WriteError(w http.ResponseWriter, err error) {
	var appErr *errs.AppError
	if !errors.As(err, &appErr) {
		log.Printf("internal error: %v", err)
		appErr = errs.ErrInternal
	}
	writeJSON(w, appErr.HTTP, envelope{OK: false, Error: &errorBody{
		Code:    appErr.Code,
		Message: appErr.Message,
		Details: appErr.Details(),
	}})
}

// DecodeJSON 解码请求体（上限 1MB）。失败时已写出错误响应，handler 直接 return。
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		WriteError(w, errs.ErrBadRequest)
		return false
	}
	return true
}
