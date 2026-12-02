package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
)

var (
	testKeyOnce sync.Once
	testKeyVal  *rsa.PrivateKey
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	testKeyOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		testKeyVal = key
	})
	return testKeyVal
}

func accessToken(t *testing.T, key *rsa.PrivateKey, role, userID string, expires time.Time) string {
	t.Helper()
	if userID == "" {
		userID = uuid.NewString()
	}
	claims := authn.Claims{
		Role:            role,
		PseudonymID:     uuid.NewString(),
		PseudonymHandle: "tester",
		ActorRef:        "act_" + strings.Repeat("a", 26),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "olion-auth",
			Audience:  jwt.ClaimStrings{"olion-api"},
			Subject:   userID,
			ExpiresAt: jwt.NewNumericDate(expires),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			ID:        uuid.NewString(),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signed
}

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

type recorder struct {
	mu   sync.Mutex
	reqs []recordedRequest
}

func (r *recorder) record(req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.reqs = append(r.reqs, recordedRequest{
		Method: req.Method, Path: req.URL.Path, Query: req.URL.RawQuery,
		Header: req.Header.Clone(), Body: string(body),
	})
	r.mu.Unlock()
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

func (r *recorder) last(t *testing.T) recordedRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.reqs) == 0 {
		t.Fatal("upstream tidak menerima request")
	}
	return r.reqs[len(r.reqs)-1]
}

func startUpstream(t *testing.T, status int, body string) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(r)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

type testGateway struct {
	cfg     Config
	key     *rsa.PrivateKey
	server  *httptest.Server
	handler http.Handler
}

func newTestGateway(t *testing.T, authURL, discussionURL, moderationURL, analyticsURL string, mutate func(*Config)) *testGateway {
	t.Helper()
	key := testKey(t)
	cfg := Config{
		Addr:           ":0",
		AppEnv:         "test",
		LogLevel:       logx.LevelError,
		AuthURL:        authURL,
		DiscussionURL:  discussionURL,
		ModerationURL:  moderationURL,
		AnalyticsURL:   analyticsURL,
		Issuer:         "olion-auth",
		Audience:       "olion-api",
		AllowedOrigins: []string{"https://app.example"},
		ProxyTimeout:   5 * time.Second,
		AuthRate:       RateLimit{Limit: 100, Window: time.Minute},
		EmailRate:      RateLimit{Limit: 100, Window: time.Minute},
		WriteRate:      RateLimit{Limit: 100, Window: time.Minute},
		SearchRate:     RateLimit{Limit: 100, Window: time.Minute},
		ReadRate:       RateLimit{Limit: 1000, Window: time.Minute},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	logger := logx.New(logx.Config{Service: "gateway-test", Environment: "test", Level: logx.LevelError, Output: io.Discard})
	gw, err := NewGateway(cfg, logger, authn.NewLocalVerifier("test", &key.PublicKey, cfg.Issuer, cfg.Audience))
	if err != nil {
		t.Fatalf("new gateway: %v", err)
	}
	srv := httptest.NewServer(gw.Handler())
	t.Cleanup(func() {
		srv.Close()
		logger.Close()
	})
	return &testGateway{cfg: cfg, key: key, server: srv, handler: gw.Handler()}
}

func (g *testGateway) do(t *testing.T, method, path, token string, body []byte, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, g.server.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	payload, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp, payload
}

func decodeError(t *testing.T, payload []byte) httpx.ErrorEnvelope {
	t.Helper()
	var envelope httpx.ErrorEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("decode error envelope %q: %v", payload, err)
	}
	return envelope
}

func TestGatewayPublicProxyAndCorrelation(t *testing.T) {
	upstream, rec := startUpstream(t, http.StatusOK, `{"data":[],"meta":{"request_id":"upstream"}}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", nil)

	requestID := uuid.NewString()
	traceID := strings.Repeat("a", 32)
	traceparent := "00-" + traceID + "-" + strings.Repeat("b", 16) + "-01"
	resp, body := g.do(t, http.MethodGet, "/api/v1/categories?x=1", "original-token", nil, map[string]string{
		httpx.HeaderRequestID:   requestID,
		httpx.HeaderTraceparent: traceparent,
		"X-Internal-Key":        "must-not-leak",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get(httpx.HeaderRequestID); got != requestID {
		t.Fatalf("response request id = %q, want %q", got, requestID)
	}
	if got := resp.Header.Get(httpx.HeaderTraceID); got != traceID {
		t.Fatalf("response trace id = %q, want %q", got, traceID)
	}

	got := rec.last(t)
	if got.Path != "/api/v1/categories" || got.Query != "x=1" {
		t.Fatalf("upstream path = %q?%q", got.Path, got.Query)
	}
	if got.Header.Get(httpx.HeaderRequestID) != requestID {
		t.Fatalf("upstream request id = %q", got.Header.Get(httpx.HeaderRequestID))
	}
	if got.Header.Get(httpx.HeaderTraceparent) != traceparent {
		t.Fatalf("upstream traceparent = %q", got.Header.Get(httpx.HeaderTraceparent))
	}
	if got.Header.Get("Authorization") != "Bearer original-token" {
		t.Fatalf("authorization was not forwarded verbatim: %q", got.Header.Get("Authorization"))
	}
	if got.Header.Get("X-Internal-Key") != "" {
		t.Fatal("internal key leaked to upstream")
	}
	if got.Header.Get("X-Forwarded-For") == "" {
		t.Fatal("X-Forwarded-For missing")
	}
}

func TestGatewayAuthAndRBAC(t *testing.T) {
	upstream, rec := startUpstream(t, http.StatusOK, `{"data":{"ok":true},"meta":{}}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", nil)
	user := accessToken(t, g.key, authn.RoleUser, "", time.Now().Add(15*time.Minute))
	moderator := accessToken(t, g.key, authn.RoleModerator, "", time.Now().Add(15*time.Minute))
	expired := accessToken(t, g.key, authn.RoleUser, "", time.Now().Add(-time.Hour))

	resp, body := g.do(t, http.MethodGet, "/api/v1/users/me", "", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, body = %s", resp.StatusCode, body)
	}
	if decodeError(t, body).Error.Code != httpx.CodeUnauthenticated {
		t.Fatalf("anonymous code = %s", decodeError(t, body).Error.Code)
	}
	if rec.count() != 0 {
		t.Fatal("anonymous request reached upstream")
	}

	resp, body = g.do(t, http.MethodGet, "/api/v1/users/me", user, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user status = %d, body = %s", resp.StatusCode, body)
	}

	resp, body = g.do(t, http.MethodGet, "/api/v1/moderation/reports", user, nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("user moderation status = %d, body = %s", resp.StatusCode, body)
	}
	resp, body = g.do(t, http.MethodGet, "/api/v1/moderation/reports", moderator, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("moderator status = %d, body = %s", resp.StatusCode, body)
	}

	resp, body = g.do(t, http.MethodGet, "/api/v1/users/me", expired, nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired status = %d, body = %s", resp.StatusCode, body)
	}
	if code := decodeError(t, body).Error.Code; code != httpx.CodeTokenExpired {
		t.Fatalf("expired code = %s", code)
	}

	resp, body = g.do(t, http.MethodGet, "/api/v1/discussions", "not-a-jwt", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("optional invalid status = %d, body = %s", resp.StatusCode, body)
	}
	resp, _ = g.do(t, http.MethodGet, "/api/v1/discussions", "", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("optional guest status = %d", resp.StatusCode)
	}
}

func TestGatewayInternalNeverRouted(t *testing.T) {
	upstream, rec := startUpstream(t, http.StatusOK, `{"data":{}}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, upstream.URL, nil)

	paths := []string{
		"/internal",
		"/internal/v1/content/DISCUSSION/" + uuid.NewString(),
		"/internal/v1/content/COMMENT/" + uuid.NewString() + "/visibility",
	}
	for _, p := range paths {
		resp, body := g.do(t, http.MethodGet, p, "", nil, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s status = %d, body = %s", p, resp.StatusCode, body)
		}
	}
	resp, body := g.do(t, http.MethodOptions, "/internal/v1/content/DISCUSSION/x", "", nil, map[string]string{
		"Origin":                        "https://app.example",
		"Access-Control-Request-Method": http.MethodGet,
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("internal preflight status = %d, body = %s", resp.StatusCode, body)
	}
	if rec.count() != 0 {
		t.Fatalf("internal request reached upstream %d times", rec.count())
	}
}

func TestGatewayRateLimits(t *testing.T) {
	upstream, _ := startUpstream(t, http.StatusOK, `{"data":{}}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", func(cfg *Config) {
		cfg.AuthRate = RateLimit{Limit: 2, Window: time.Minute}
		cfg.EmailRate = RateLimit{Limit: 1, Window: time.Minute}
	})

	for i := 0; i < 2; i++ {
		resp, body := g.do(t, http.MethodPost, "/api/v1/auth/login", "", []byte(`{"email":"a@example.com","password":"x"}`), nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login %d status = %d, body = %s", i, resp.StatusCode, body)
		}
	}
	resp, body := g.do(t, http.MethodPost, "/api/v1/auth/login", "", []byte(`{}`), nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate limited status = %d, body = %s", resp.StatusCode, body)
	}
	if resp.Header.Get(httpx.HeaderRetryAfter) == "" {
		t.Fatal("Retry-After missing")
	}
	if code := decodeError(t, body).Error.Code; code != httpx.CodeRateLimited {
		t.Fatalf("rate limit code = %s", code)
	}

	resp, body = g.do(t, http.MethodPost, "/api/v1/auth/verify-email/request", "", []byte(`{"email":"a@example.com"}`), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("email request status = %d, body = %s", resp.StatusCode, body)
	}
	resp, body = g.do(t, http.MethodPost, "/api/v1/auth/verify-email/request", "", []byte(`{"email":"a@example.com"}`), nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("email rate status = %d, body = %s", resp.StatusCode, body)
	}
}

func TestGatewayWriteLimitPerUser(t *testing.T) {
	upstream, _ := startUpstream(t, http.StatusCreated, `{"data":{"id":"x"}}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", func(cfg *Config) {
		cfg.WriteRate = RateLimit{Limit: 2, Window: time.Minute}
	})
	first := accessToken(t, g.key, authn.RoleUser, "", time.Now().Add(15*time.Minute))
	second := accessToken(t, g.key, authn.RoleUser, "", time.Now().Add(15*time.Minute))
	body := []byte(`{"title":"hello"}`)

	for i := 0; i < 2; i++ {
		resp, payload := g.do(t, http.MethodPost, "/api/v1/discussions", first, body, nil)
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("first user write %d status = %d, body = %s", i, resp.StatusCode, payload)
		}
	}
	resp, payload := g.do(t, http.MethodPost, "/api/v1/discussions", first, body, nil)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("first user limit status = %d, body = %s", resp.StatusCode, payload)
	}
	resp, payload = g.do(t, http.MethodPost, "/api/v1/discussions", second, body, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("second user status = %d, body = %s", resp.StatusCode, payload)
	}
}

func TestGatewayCORS(t *testing.T) {
	upstream, rec := startUpstream(t, http.StatusOK, `{"data":[]}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", nil)

	resp, body := g.do(t, http.MethodOptions, "/api/v1/discussions", "", nil, map[string]string{
		"Origin":                         "https://app.example",
		"Access-Control-Request-Method":  http.MethodPost,
		"Access-Control-Request-Headers": "Authorization, Content-Type",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("preflight status = %d, body = %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://app.example" {
		t.Fatalf("allow origin = %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("allow credentials = %q", got)
	}
	if !strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), http.MethodPost) {
		t.Fatalf("allow methods = %q", resp.Header.Get("Access-Control-Allow-Methods"))
	}
	if rec.count() != 0 {
		t.Fatal("preflight reached upstream")
	}

	resp, body = g.do(t, http.MethodGet, "/api/v1/categories", "", nil, map[string]string{"Origin": "https://app.example"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cors get status = %d, body = %s", resp.StatusCode, body)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "https://app.example" {
		t.Fatal("CORS header missing on actual response")
	}

	resp, body = g.do(t, http.MethodGet, "/api/v1/categories", "", nil, map[string]string{"Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("evil origin status = %d, body = %s", resp.StatusCode, body)
	}
}

func TestGatewayAnalytics(t *testing.T) {
	upstream, _ := startUpstream(t, http.StatusOK, `{"data":{}}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", nil)
	moderator := accessToken(t, g.key, authn.RoleModerator, "", time.Now().Add(15*time.Minute))
	resp, body := g.do(t, http.MethodGet, "/api/v1/analytics/overview", moderator, nil, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured analytics status = %d, body = %s", resp.StatusCode, body)
	}
	if code := decodeError(t, body).Error.Code; code != httpx.CodeUpstreamUnavailable {
		t.Fatalf("analytics code = %s", code)
	}

	analytics, rec := startUpstream(t, http.StatusOK, `{"data":{"total":1}}`)
	g2 := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, analytics.URL, nil)
	moderator = accessToken(t, g2.key, authn.RoleModerator, "", time.Now().Add(15*time.Minute))
	admin := accessToken(t, g2.key, authn.RoleAdmin, "", time.Now().Add(15*time.Minute))

	resp, body = g2.do(t, http.MethodGet, "/api/v1/analytics/overview", moderator, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("analytics status = %d, body = %s", resp.StatusCode, body)
	}
	resp, body = g2.do(t, http.MethodGet, "/api/v1/analytics/pipeline/errors", moderator, nil, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("moderator pipeline status = %d, body = %s", resp.StatusCode, body)
	}
	resp, body = g2.do(t, http.MethodGet, "/api/v1/analytics/pipeline/errors", admin, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin pipeline status = %d, body = %s", resp.StatusCode, body)
	}
	if rec.count() != 2 {
		t.Fatalf("analytics upstream count = %d, want 2", rec.count())
	}
}

func TestGatewayUpstreamFailure(t *testing.T) {
	upstream, _ := startUpstream(t, http.StatusOK, `{"data":[]}`)
	deadURL := upstream.URL
	upstream.Close()
	g := newTestGateway(t, deadURL, deadURL, deadURL, "", nil)
	resp, body := g.do(t, http.MethodGet, "/api/v1/categories", "", nil, nil)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("dead upstream status = %d, body = %s", resp.StatusCode, body)
	}
	if code := decodeError(t, body).Error.Code; code != httpx.CodeUpstreamUnavailable {
		t.Fatalf("dead upstream code = %s", code)
	}
}

func TestGatewayRequestIDAndBodyLimit(t *testing.T) {
	upstream, rec := startUpstream(t, http.StatusOK, `{"data":[]}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", nil)

	resp, body := g.do(t, http.MethodGet, "/api/v1/categories", "", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	if _, err := uuid.Parse(resp.Header.Get(httpx.HeaderRequestID)); err != nil {
		t.Fatalf("generated request id invalid: %v", err)
	}
	if !httpx.IsValidTraceID(resp.Header.Get(httpx.HeaderTraceID)) {
		t.Fatalf("generated trace id invalid: %q", resp.Header.Get(httpx.HeaderTraceID))
	}

	large := bytes.Repeat([]byte("a"), httpx.MaxBodyBytes+1)
	resp, body = g.do(t, http.MethodPost, "/api/v1/auth/login", "", large, nil)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body status = %d, body = %s", resp.StatusCode, body)
	}
	if code := decodeError(t, body).Error.Code; code != httpx.CodeBadRequest {
		t.Fatalf("large body code = %s", code)
	}
	if rec.count() != 1 {
		t.Fatalf("upstream count = %d, want 1", rec.count())
	}
}

func TestGatewayInvalidRequestIDReplaced(t *testing.T) {
	upstream, rec := startUpstream(t, http.StatusOK, `{"data":[]}`)
	g := newTestGateway(t, upstream.URL, upstream.URL, upstream.URL, "", nil)
	resp, body := g.do(t, http.MethodGet, "/api/v1/categories", "", nil, map[string]string{
		httpx.HeaderRequestID: "not-a-uuid",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, body)
	}
	got := rec.last(t).Header.Get(httpx.HeaderRequestID)
	if got == "not-a-uuid" {
		t.Fatal("invalid request id was forwarded")
	}
	if _, err := uuid.Parse(got); err != nil {
		t.Fatalf("forwarded request id invalid: %v", err)
	}
}
