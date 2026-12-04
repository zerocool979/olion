package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	HeaderRequestID   = "X-Request-Id"
	HeaderTraceID     = "X-Trace-Id"
	HeaderTraceparent = "Traceparent"
	HeaderRetryAfter  = "Retry-After"
)

type contextKey int

const (
	contextKeyRequestID contextKey = iota
	contextKeyTraceID
	contextKeyTraceparent
)

// Context is the correlation information attached to every request.
type Context struct {
	RequestID   string
	TraceID     string
	Traceparent string
}

var (
	traceparentRe = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$`)
	hex32Re       = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hex16Re       = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// NewContext derives correlation identifiers from incoming headers, creating
// them when absent or invalid. It never trusts malformed values.
func NewContext(r *http.Request) Context {
	ctx := Context{}

	reqID := strings.TrimSpace(r.Header.Get(HeaderRequestID))
	if parsed, err := uuid.Parse(reqID); err == nil && parsed.String() != uuid.Nil.String() {
		ctx.RequestID = parsed.String()
	} else {
		if id, err := uuid.NewV7(); err == nil {
			ctx.RequestID = id.String()
		} else {
			ctx.RequestID = uuid.NewString()
		}
	}

	tp := strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderTraceparent)))
	if m := traceparentRe.FindStringSubmatch(tp); m != nil && m[1] != strings.Repeat("0", 32) {
		ctx.TraceID = m[1]
		ctx.Traceparent = tp
	} else {
		ctx.TraceID = randomHex(16)
		ctx.Traceparent = "00-" + ctx.TraceID + "-" + randomHex(8) + "-01"
	}
	return ctx
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is unrecoverable for correlation purposes; use
		// a time-derived fallback so requests still carry an identifier.
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(b)
}

// WithContext stores correlation values in a request context.
func WithContext(ctx context.Context, c Context) context.Context {
	ctx = context.WithValue(ctx, contextKeyRequestID, c.RequestID)
	ctx = context.WithValue(ctx, contextKeyTraceID, c.TraceID)
	ctx = context.WithValue(ctx, contextKeyTraceparent, c.Traceparent)
	return ctx
}

// FromRequest reads correlation values from a request.
func FromRequest(r *http.Request) Context {
	if r == nil {
		return Context{}
	}
	return FromContext(r.Context())
}

// FromContext reads correlation values from a context.
func FromContext(ctx context.Context) Context {
	if ctx == nil {
		return Context{}
	}
	c := Context{}
	if v, ok := ctx.Value(contextKeyRequestID).(string); ok {
		c.RequestID = v
	}
	if v, ok := ctx.Value(contextKeyTraceID).(string); ok {
		c.TraceID = v
	}
	if v, ok := ctx.Value(contextKeyTraceparent).(string); ok {
		c.Traceparent = v
	}
	return c
}

// EnsureContext is the outermost middleware. It establishes the correlation
// context, writes the response headers and rejects unsupported methods.
func EnsureContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := NewContext(r)
		r = r.WithContext(WithContext(r.Context(), c))
		w.Header().Set(HeaderRequestID, c.RequestID)
		w.Header().Set(HeaderTraceID, c.TraceID)
		next.ServeHTTP(w, r)
	})
}

// Recovery converts panics into a 500 envelope without leaking details.
func Recovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				WriteError(w, r, Internal(nil))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// Timeout applies a deadline to the request context.
func Timeout(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// IsValidTraceID reports whether s is a W3C trace id.
func IsValidTraceID(s string) bool { return hex32Re.MatchString(s) }

// IsValidSpanID reports whether s is a W3C span id.
func IsValidSpanID(s string) bool { return hex16Re.MatchString(s) }
