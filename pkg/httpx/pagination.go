package httpx

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	DefaultLimit = 20
	MinLimit     = 1
	MaxLimit     = 50
)

// Cursor is the opaque keyset cursor. C is the created_at of the last row,
// I is its id, and S is the score for score-ordered lists.
type Cursor struct {
	CreatedAt time.Time `json:"c"`
	ID        string    `json:"i"`
	Score     *int64    `json:"s,omitempty"`
}

// EncodeCursor serializes a cursor as base64url text.
func EncodeCursor(c Cursor) string {
	c.CreatedAt = c.CreatedAt.UTC().Truncate(time.Millisecond)
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor parses an opaque cursor.
func DecodeCursor(raw string) (Cursor, error) {
	var c Cursor
	if raw == "" {
		return c, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return c, errors.New("cursor tidak valid")
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, errors.New("cursor tidak valid")
	}
	if c.CreatedAt.IsZero() || c.ID == "" {
		return c, errors.New("cursor tidak valid")
	}
	if _, err := time.Parse(time.RFC3339Nano, c.CreatedAt.Format(time.RFC3339Nano)); err != nil {
		return c, errors.New("cursor tidak valid")
	}
	return c, nil
}

// ParseLimit validates the limit query parameter.
func ParseLimit(values url.Values) (int, *Error) {
	raw := values.Get("limit")
	if raw == "" {
		return DefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < MinLimit || n > MaxLimit {
		return 0, ValidationFailed(FieldError{
			Field: "limit", Issue: "OUT_OF_RANGE",
			Message: "Limit harus berupa angka antara 1 dan 50.",
		})
	}
	return n, nil
}

// ParseCursor validates the cursor query parameter.
func ParseCursor(values url.Values) (Cursor, *Error) {
	c, err := DecodeCursor(values.Get("cursor"))
	if err != nil {
		return Cursor{}, ValidationFailed(FieldError{
			Field: "cursor", Issue: "INVALID",
			Message: "Cursor tidak valid. Ulangi dari awal.",
		})
	}
	return c, nil
}

// PageFromRows builds pagination metadata from limit+1 query results.
func PageFromRows[T any](rows []T, limit int, cursorOf func(T) Cursor) (Page, []T) {
	page := Page{Limit: limit}
	if len(rows) <= limit {
		return page, rows
	}
	page.HasMore = true
	page.NextCursor = EncodeCursor(cursorOf(rows[limit-1]))
	return page, rows[:limit]
}

// FormatTime renders timestamps exactly as the contract requires:
// UTC, millisecond precision and a trailing Z.
func FormatTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// ParseTime parses the contract timestamp format and RFC3339 variants.
func ParseTime(raw string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02T15:04:05.000Z", time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("waktu tidak valid")
}

// RetryAfterHeader sets the Retry-After response header.
func RetryAfterHeader(w http.ResponseWriter, seconds int) {
	if seconds < 1 {
		seconds = 1
	}
	w.Header().Set(HeaderRetryAfter, strconv.Itoa(seconds))
}
