// Package httpx contains the HTTP contract primitives shared by every OLION
// Go service: the response envelope, error mapping, request/trace context,
// cursor pagination and JSON helpers.
package httpx

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Envelope is the success response shape described in section 6.1 of the
// Phase 0 contract. Meta is always present on success responses.
type Envelope struct {
	Data any   `json:"data"`
	Meta *Meta `json:"meta,omitempty"`
}

// Meta carries request correlation and optional pagination information.
type Meta struct {
	RequestID       string `json:"request_id"`
	Page            *Page  `json:"page,omitempty"`
	RefreshRequired *bool  `json:"refresh_required,omitempty"`
}

// ErrorEnvelope is the only error response shape exposed to clients.
type ErrorEnvelope struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail never contains stack traces or database messages.
type ErrorDetail struct {
	Code      string       `json:"code"`
	Message   string       `json:"message"`
	Details   []FieldError `json:"details,omitempty"`
	RequestID string       `json:"request_id"`
	TraceID   string       `json:"trace_id"`
}

// FieldError describes one validation failure. AvailableAt is only set by
// PSEUDONYM_COOLDOWN, as required by section 6.3 of the contract.
type FieldError struct {
	Field       string `json:"field"`
	Issue       string `json:"issue"`
	Message     string `json:"message"`
	AvailableAt string `json:"available_at,omitempty"`
}

// Page is the cursor pagination metadata.
type Page struct {
	Limit      int    `json:"limit"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// Error codes are frozen by the API contract.
const (
	CodeBadRequest          = "BAD_REQUEST"
	CodeValidationFailed    = "VALIDATION_FAILED"
	CodeInvalidCredentials  = "INVALID_CREDENTIALS"
	CodeUnauthenticated     = "UNAUTHENTICATED"
	CodeTokenExpired        = "TOKEN_EXPIRED"
	CodeForbidden           = "FORBIDDEN"
	CodeEmailNotVerified    = "EMAIL_NOT_VERIFIED"
	CodeAccountDisabled     = "ACCOUNT_DISABLED"
	CodeNotFound            = "NOT_FOUND"
	CodeConflict            = "CONFLICT"
	CodePseudonymTaken      = "PSEUDONYM_TAKEN"
	CodePseudonymCooldown   = "PSEUDONYM_COOLDOWN"
	CodeDuplicateReport     = "DUPLICATE_REPORT"
	CodeAlreadyResolved     = "ALREADY_RESOLVED"
	CodeRateLimited         = "RATE_LIMITED"
	CodeUpstreamUnavailable = "UPSTREAM_UNAVAILABLE"
	CodeInternal            = "INTERNAL"
)

// Error is the transport-safe application error used across services.
type Error struct {
	Status  int
	Code    string
	Message string
	Details []FieldError
	Cause   error
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.Cause != nil {
		return e.Message + ": " + e.Cause.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

// NewError builds an application error.
func NewError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// Wrap attaches an internal cause. The cause is logged, never serialized.
func (e *Error) Wrap(err error) *Error {
	e.Cause = err
	return e
}

// WithDetails attaches validation details.
func (e *Error) WithDetails(details ...FieldError) *Error {
	e.Details = append(e.Details, details...)
	return e
}

// Common constructors -------------------------------------------------------

func BadRequest(message string) *Error {
	return NewError(http.StatusBadRequest, CodeBadRequest, message)
}

func Unauthenticated(message string) *Error {
	return NewError(http.StatusUnauthorized, CodeUnauthenticated, message)
}

func InvalidCredentials() *Error {
	return NewError(http.StatusUnauthorized, CodeInvalidCredentials, "Email atau password salah.")
}

func Forbidden(message string) *Error {
	return NewError(http.StatusForbidden, CodeForbidden, message)
}

func NotFound(message string) *Error {
	return NewError(http.StatusNotFound, CodeNotFound, message)
}

func Conflict(code, message string) *Error {
	return NewError(http.StatusConflict, code, message)
}

func ValidationFailed(details ...FieldError) *Error {
	return NewError(http.StatusUnprocessableEntity, CodeValidationFailed, "Permintaan tidak valid.").
		WithDetails(details...)
}

func Internal(err error) *Error {
	return NewError(http.StatusInternalServerError, CodeInternal, "Terjadi kesalahan internal. Silakan coba lagi.").Wrap(err)
}

func Upstream(err error) *Error {
	return NewError(http.StatusBadGateway, CodeUpstreamUnavailable, "Layanan terkait sedang tidak tersedia. Silakan coba lagi.").Wrap(err)
}

func RateLimited(retryAfter time.Duration) *Error {
	e := NewError(http.StatusTooManyRequests, CodeRateLimited, "Terlalu banyak permintaan. Coba lagi nanti.")
	if retryAfter > 0 {
		e.Details = append(e.Details, FieldError{Field: "retry_after", Issue: "RATE_LIMITED", Message: retryAfter.Round(time.Second).String()})
	}
	return e
}

// AsError converts any error to the transport-safe form.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var appErr *Error
	if errors.As(err, &appErr) {
		return appErr
	}
	return Internal(err)
}

// WriteJSON writes a success envelope and sets the correlation headers.
func WriteJSON(w http.ResponseWriter, r *http.Request, status int, data any, meta *Meta) {
	ctx := FromRequest(r)
	if meta == nil {
		meta = &Meta{}
	}
	if meta.RequestID == "" {
		meta.RequestID = ctx.RequestID
	}
	writeHeaders(w, ctx)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if status == http.StatusNoContent || data == nil && status == http.StatusNoContent {
		return
	}
	_ = json.NewEncoder(w).Encode(Envelope{Data: data, Meta: meta})
}

// WriteData writes a success response with request metadata.
func WriteData(w http.ResponseWriter, r *http.Request, status int, data any) {
	WriteJSON(w, r, status, data, nil)
}

// WritePage writes a cursor-paginated success response.
func WritePage(w http.ResponseWriter, r *http.Request, status int, data any, page Page) {
	WriteJSON(w, r, status, data, &Meta{Page: &page})
}

// WriteNoContent writes a 204 response with correlation headers.
func WriteNoContent(w http.ResponseWriter, r *http.Request) {
	ctx := FromRequest(r)
	writeHeaders(w, ctx)
	w.WriteHeader(http.StatusNoContent)
}

// WriteError maps an error to the public envelope. Internal causes are not
// serialized.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := FromRequest(r)
	appErr := AsError(err)
	writeHeaders(w, ctx)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if appErr.Status == 0 {
		appErr.Status = http.StatusInternalServerError
	}
	w.WriteHeader(appErr.Status)
	_ = json.NewEncoder(w).Encode(ErrorEnvelope{Error: ErrorDetail{
		Code:      appErr.Code,
		Message:   appErr.Message,
		Details:   appErr.Details,
		RequestID: ctx.RequestID,
		TraceID:   ctx.TraceID,
	}})
}

func writeHeaders(w http.ResponseWriter, ctx Context) {
	if ctx.RequestID != "" {
		w.Header().Set(HeaderRequestID, ctx.RequestID)
	}
	if ctx.TraceID != "" {
		w.Header().Set(HeaderTraceID, ctx.TraceID)
	}
}
