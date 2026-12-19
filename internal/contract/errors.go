package contract

import (
	"errors"
	"fmt"
)

// Code 是统一错误码（规格第 10.5.1 节）。
type Code string

const (
	CodeInvalidInput            Code = "invalid_input"
	CodeUnauthenticated         Code = "unauthenticated"
	CodeInsufficientScope       Code = "insufficient_scope"
	CodeForbidden               Code = "forbidden"
	CodeConfirmationUnavailable Code = "confirmation_unavailable"
	CodeNotFound                Code = "not_found"
	CodeConflict                Code = "conflict"
	CodeConfirmationRequired    Code = "confirmation_required"
	CodeConfirmationPending     Code = "confirmation_pending"
	CodeValidationFailed        Code = "validation_failed"
	CodeRuleViolated            Code = "rule_violated"
	CodeRecordLocked            Code = "record_locked"
	CodeRateLimited             Code = "rate_limited"
	CodeBudgetExceeded          Code = "budget_exceeded"
	CodePriceMissing            Code = "price_missing"
	CodeUnavailable             Code = "unavailable"
	CodeInternal                Code = "internal"
)

// HTTPStatus 返回错误码对应的 HTTP 状态码。
func (c Code) HTTPStatus() int {
	switch c {
	case CodeInvalidInput:
		return 400
	case CodeUnauthenticated:
		return 401
	case CodeInsufficientScope, CodeForbidden, CodeConfirmationUnavailable:
		return 403
	case CodeNotFound:
		return 404
	case CodeConflict:
		return 409
	case CodeConfirmationRequired, CodeConfirmationPending:
		return 428
	case CodeValidationFailed, CodeRuleViolated, CodeRecordLocked:
		return 422
	case CodeRateLimited:
		return 429
	case CodeBudgetExceeded:
		return 402
	case CodePriceMissing:
		return 422
	case CodeUnavailable:
		return 503
	}
	return 500
}

// FieldError 是字段级错误。
type FieldError struct {
	Field   string `json:"field"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// Error 是对外错误结构。
type Error struct {
	Code         Code           `json:"code"`
	Message      string         `json:"message"`
	FieldErrors  []FieldError   `json:"fieldErrors,omitempty"`
	Hint         string         `json:"hint,omitempty"`
	Retryable    bool           `json:"retryable"`
	RetryAfterMs int64          `json:"retryAfterMs,omitempty"`
	TraceID      string         `json:"traceId,omitempty"`
	Details      map[string]any `json:"details,omitempty"` // 例如确认指引的 confirmUrl、confirmationId、expiresAt
	cause        error
}

// DetailContextOverflow 是 Error.Details 中的标记键：值为 true 表示模型服务因输入超过上下文长度而拒绝（ADR-465）。
const DetailContextOverflow = "contextOverflow"

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }
func (e *Error) Unwrap() error { return e.cause }

// Errorf 构造错误。
func Errorf(code Code, format string, a ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, a...)}
}

// Wrap 以 cause 构造错误（cause 不对外暴露）。
func Wrap(code Code, cause error, msg string) *Error {
	return &Error{Code: code, Message: msg, cause: cause}
}

// AsError 把任意错误转换为对外错误；非 *Error 的错误为 internal（不暴露内部细节）。
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternal, Message: "内部错误", cause: err}
}
