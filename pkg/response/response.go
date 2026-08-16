// Package response defines the unified API response shape and error codes.
package response

import (
	"encoding/json"
	"net/http"
)

// Standard error codes.
const (
	CodeOK         = 0
	CodeValidation = 1001 // field validation failed
	CodeNotFound   = 1002 // resource not found
	CodeConflict   = 1003 // duplicate / capacity full / time overlap
	CodeBusiness   = 1004 // business rule violation
	CodeDateRange  = 1005 // incomplete or invalid date range
	CodeInternal   = 5000 // unexpected internal error
)

// Body is the unified response envelope.
type Body struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    any             `json:"data,omitempty"`
	Errors  map[string]string `json:"errors,omitempty"`
}

// Error implements error.
type Error struct {
	Code    int
	Message string
	Errors  map[string]string
	Status  int // HTTP status
}

func (e *Error) Error() string { return e.Message }

// NewError builds a typed Error.
func NewError(code int, status int, msg string) *Error {
	return &Error{Code: code, Status: status, Message: msg}
}

// ValidationError carries field-level messages.
func ValidationError(errs map[string]string) *Error {
	return &Error{Code: CodeValidation, Status: http.StatusBadRequest, Message: "字段校验失败", Errors: errs}
}

// Write sends a success response.
func Write(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Body{Code: CodeOK, Message: "ok", Data: data})
}

// WriteError sends an error response.
func WriteError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if e, ok := err.(*Error); ok {
		w.WriteHeader(e.Status)
		_ = json.NewEncoder(w).Encode(Body{Code: e.Code, Message: e.Message, Errors: e.Errors})
		return
	}
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(Body{Code: CodeInternal, Message: "内部错误"})
}
