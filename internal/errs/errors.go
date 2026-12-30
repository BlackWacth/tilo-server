// Package errs 定义统一的业务错误：错误码段与完整表见 docs/ERROR_CODES.md。
package errs

import "fmt"

// AppError 业务错误。Code 是对外的错误码（客户端据此分支处理），HTTP 是对应 HTTP 状态码。
type AppError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	HTTP    int    `json:"-"`

	details interface{}
}

func (e *AppError) Error() string { return fmt.Sprintf("[%d] %s", e.Code, e.Message) }

func New(code, httpStatus int, message string) *AppError {
	return &AppError{Code: code, Message: message, HTTP: httpStatus}
}

// WithDetails 返回附带字段级错误明细的副本（预定义错误是不可变共享值，不能原地改）。
func (e *AppError) WithDetails(d interface{}) *AppError {
	c := *e
	c.details = d
	return &c
}

func (e *AppError) Details() interface{} { return e.details }

// FieldError 字段级校验错误，作为 ErrValidation 的 details。
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// 预定义错误。各模块新增错误在各自文件里追加，错误码段见 docs/ERROR_CODES.md。
var (
	ErrBadRequest       = New(40000, 400, "invalid request")
	ErrNotFound         = New(40001, 404, "resource not found")
	ErrMethodNotAllowed = New(40002, 405, "method not allowed")
	ErrInternal         = New(50000, 500, "internal server error")

	// auth 模块（10xxx）
	ErrUsernameTaken      = New(10001, 409, "username already taken")
	ErrInvalidCredentials = New(10002, 401, "invalid username or password")
	ErrValidation         = New(10003, 400, "validation failed")
	ErrTokenInvalid       = New(10004, 401, "token invalid")
	ErrTokenExpired       = New(10005, 401, "token expired")
	ErrRefreshRevoked     = New(10006, 401, "refresh token revoked")

	// content 模块（20xxx）：词表/句子/查询
	ErrWordNotFound    = New(20001, 404, "word not found")
	ErrNotInDict       = New(20002, 404, "not in dictionary")
	ErrInvalidQuery    = New(20003, 400, "invalid query params")
	ErrContentNotReady = New(20004, 503, "content not ready")
	ErrResNotFound     = New(20005, 404, "resource not found")

	// sync 模块（30xxx）：进度同步
	ErrSyncItemInvalid   = New(30001, 400, "invalid sync item")
	ErrSyncCursor        = New(30002, 400, "invalid cursor")
	ErrSyncBatchTooLarge = New(30003, 400, "batch too large")
)
