package httpx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEnsureContextGeneratesCorrelationIDs(t *testing.T) {
	var got Context
	h := EnsureContext(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = FromRequest(r)
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	h.ServeHTTP(rec, req)

	if got.RequestID == "" || rec.Header().Get(HeaderRequestID) != got.RequestID {
		t.Fatalf("request id not propagated: %+v headers=%v", got, rec.Header())
	}
	if !IsValidTraceID(got.TraceID) || rec.Header().Get(HeaderTraceID) != got.TraceID {
		t.Fatalf("trace id invalid: %+v", got)
	}
	if got.Traceparent == "" || !strings.HasPrefix(got.Traceparent, "00-"+got.TraceID+"-") {
		t.Fatalf("traceparent invalid: %q", got.Traceparent)
	}
}

func TestEnsureContextHonorsValidIncomingValues(t *testing.T) {
	var got Context
	h := EnsureContext(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = FromRequest(r)
	}))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(HeaderRequestID, "0192f1b7-3a40-7b8e-a1d2-6c9e4f5a7b30")
	req.Header.Set(HeaderTraceparent, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	h.ServeHTTP(rec, req)

	if got.RequestID != "0192f1b7-3a40-7b8e-a1d2-6c9e4f5a7b30" {
		t.Fatalf("incoming request id not honored: %q", got.RequestID)
	}
	if got.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("incoming trace id not honored: %q", got.TraceID)
	}
}

func TestErrorEnvelopeUsesContractShape(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = req.WithContext(WithContext(req.Context(), Context{RequestID: "req-1", TraceID: strings.Repeat("a", 32)}))
	WriteError(rec, req, ValidationFailed(FieldError{Field: "title", Issue: "TOO_SHORT", Message: "Judul minimal 5 karakter."}))

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d", rec.Code)
	}
	var body ErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != CodeValidationFailed || body.Error.RequestID != "req-1" || len(body.Error.Details) != 1 {
		t.Fatalf("unexpected error body: %+v", body)
	}
}

func TestCursorRoundTripAndLimit(t *testing.T) {
	now := time.Date(2026, 12, 7, 3, 21, 45, 123_000_000, time.UTC)
	raw := EncodeCursor(Cursor{CreatedAt: now, ID: "0192f1a4-7c1e-7d3a-9b53-3f6e2a1c8d10"})
	c, err := DecodeCursor(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CreatedAt.Equal(now) || c.ID == "" {
		t.Fatalf("cursor mismatch: %+v", c)
	}
	if _, appErr := ParseLimit(mapValues("limit", "0")); appErr == nil || appErr.Code != CodeValidationFailed {
		t.Fatalf("limit 0 should fail: %+v", appErr)
	}
	if n, appErr := ParseLimit(mapValues("limit", "50")); appErr != nil || n != 50 {
		t.Fatalf("limit 50 failed: %d %+v", n, appErr)
	}
	if _, appErr := ParseCursor(mapValues("cursor", "not-a-cursor")); appErr == nil {
		t.Fatal("invalid cursor accepted")
	}
}

func TestFormatTimeHasMillisecondsAndZ(t *testing.T) {
	got := FormatTime(time.Date(2026, 12, 7, 3, 21, 45, 123_999_999, time.FixedZone("x", 3600)))
	if got != "2026-12-07T02:21:45.123Z" {
		t.Fatalf("FormatTime = %q", got)
	}
}

func TestDecodeJSONRejectsUnknownFieldsAndTrailingData(t *testing.T) {
	type payload struct {
		Title string `json:"title"`
	}
	for _, body := range []string{`{"title":"ok","extra":1}`, `{"title":"ok"}{"title":"x"}`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		var dst payload
		if appErr := DecodeJSON(rec, req, &dst); appErr == nil || appErr.Status != http.StatusBadRequest {
			t.Fatalf("body %q accepted: %+v", body, appErr)
		}
	}
}

func mapValues(k, v string) map[string][]string { return map[string][]string{k: {v}} }
