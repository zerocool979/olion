//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"github.com/zerocool979/olion/pkg/server"
)

func integrationDSN(t *testing.T, key string) string {
	t.Helper()
	dsn := os.Getenv(key)
	if dsn == "" {
		t.Skipf("%s belum disetel", key)
	}
	return dsn
}

func integrationLogger() *logx.Logger {
	return logx.New(logx.Config{Service: "auth-integration", Level: logx.LevelError, Output: io.Discard})
}

func integrationPost(t *testing.T, url, path string, body any, token, cookie string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(http.MethodPost, url+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "olion_rt", Value: cookie})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	payload, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, payload
}

func integrationGet(t *testing.T, url, path, token string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url+path, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	payload, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, payload
}

type dataEnvelope struct {
	Data json.RawMessage `json:"data"`
	Meta json.RawMessage `json:"meta"`
}

func envelopeData(t *testing.T, payload []byte) json.RawMessage {
	t.Helper()
	var envelope dataEnvelope
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("decode envelope %q: %v", payload, err)
	}
	return envelope.Data
}

func findVerificationToken(t *testing.T, dir string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, file := range files {
			raw, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			match := regexp.MustCompile(`verify-email\?token=([A-Za-z0-9_-]+)`).FindSubmatch(raw)
			if len(match) == 2 {
				return string(match[1])
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("token verifikasi tidak ditemukan di mail dir")
	return ""
}

func TestAuthIntegrationRegisterVerifyLoginRefreshLogout(t *testing.T) {
	dsn := integrationDSN(t, "TEST_AUTH_DATABASE_URL")
	logger := integrationLogger()
	defer logger.Close()
	ctx := context.Background()
	pool, err := db.Open(ctx, db.Options{DSN: dsn, MaxConns: 5, AppName: "auth-integration"})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer pool.Close()

	mailDir := t.TempDir()
	cfg := Config{
		DBDSN: dsn, AppEnv: "test", Issuer: "olion-auth", Audience: "olion-api",
		KeyID: "integration", AccessTTL: 15 * time.Minute, RefreshTTL: 7 * 24 * time.Hour,
		ActorRefSecret: strings.Repeat("s", 32), BcryptCost: 10, PseudonymCooldown: 30 * 24 * time.Hour,
		CookieName: "olion_rt", CookiePath: "/api/v1/auth", CookieSecure: false,
		AppBaseURL: "http://localhost:3000", MailTransport: "file", MailDir: mailDir,
	}
	signer, err := NewSigner(nil, cfg.KeyID, cfg.Issuer, cfg.Audience, cfg.AccessTTL, true)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	writer, err := outbox.NewWriter("auth.outbox_events")
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	mailer, err := NewFileMailer(mailDir)
	if err != nil {
		t.Fatalf("new mailer: %v", err)
	}
	store := NewStore(pool)
	svc := NewService(cfg, store, signer, mailer, writer, logger)
	handler := NewHandler(cfg, svc, logger)
	srv := httptest.NewServer(server.PublicHandler(handler.Router(signer.Verifier())))
	defer srv.Close()

	email := "integration-" + strings.ToLower(strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")) + "@example.com"
	password := "StrongPassword123!"
	resp, body := integrationPost(t, srv.URL, "/api/v1/auth/register", map[string]any{"email": email, "password": password}, "", "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", resp.StatusCode, body)
	}
	var registered struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(envelopeData(t, body), &registered); err != nil {
		t.Fatalf("decode register: %v", err)
	}
	if registered.User.ID == "" {
		t.Fatal("user id kosong")
	}

	resp, body = integrationPost(t, srv.URL, "/api/v1/auth/login", map[string]any{"email": email, "password": password}, "", "")
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unverified login status = %d, body = %s", resp.StatusCode, body)
	}

	token := findVerificationToken(t, mailDir)
	resp, body = integrationPost(t, srv.URL, "/api/v1/auth/verify-email/confirm", map[string]any{"token": token}, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("verify status = %d, body = %s", resp.StatusCode, body)
	}

	resp, body = integrationPost(t, srv.URL, "/api/v1/auth/login", map[string]any{"email": email, "password": password}, "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", resp.StatusCode, body)
	}
	var login struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(envelopeData(t, body), &login); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	if login.AccessToken == "" || login.ExpiresIn != 900 {
		t.Fatalf("access token/expires_in = %q/%d", login.AccessToken, login.ExpiresIn)
	}
	cookies := resp.Cookies()
	if len(cookies) == 0 || cookies[0].Name != "olion_rt" || !cookies[0].HttpOnly {
		t.Fatalf("refresh cookie = %+v", cookies)
	}
	if cookies[0].Path != "/api/v1/auth" {
		t.Fatalf("cookie path = %q", cookies[0].Path)
	}

	resp, body = integrationGet(t, srv.URL, "/api/v1/users/me", login.AccessToken)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("me status = %d, body = %s", resp.StatusCode, body)
	}

	availableHandle := "avail_" + strings.ReplaceAll(time.Now().Format("150405.000"), ".", "")
	resp, body = integrationGet(t, srv.URL, "/api/v1/pseudonyms/availability?handle="+availableHandle, "")
	if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(`"available":true`)) {
		t.Fatalf("availability status = %d, body = %s", resp.StatusCode, body)
	}

	resp, body = integrationPost(t, srv.URL, "/api/v1/users/me/pseudonyms", map[string]any{"handle": availableHandle}, login.AccessToken, "")
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("pseudonym cooldown status = %d, body = %s", resp.StatusCode, body)
	}
	var appErr struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &appErr); err != nil || appErr.Error.Code != "PSEUDONYM_COOLDOWN" {
		t.Fatalf("cooldown error = %+v, unmarshal err = %v, body = %s", appErr.Error, err, body)
	}

	resp, body = integrationPost(t, srv.URL, "/api/v1/users/me/pseudonyms", map[string]any{"handle": "ab"}, login.AccessToken, "")
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid handle status = %d, body = %s", resp.StatusCode, body)
	}

	resp, body = integrationPost(t, srv.URL, "/api/v1/auth/refresh", nil, "", cookies[0].Value)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status = %d, body = %s", resp.StatusCode, body)
	}
	refreshed := resp.Cookies()
	if len(refreshed) == 0 || refreshed[0].Value == cookies[0].Value {
		t.Fatal("refresh cookie was not rotated")
	}

	resp, body = integrationPost(t, srv.URL, "/api/v1/auth/refresh", nil, "", cookies[0].Value)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refresh reuse status = %d, body = %s", resp.StatusCode, body)
	}

	var loginAfter struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(envelopeData(t, body), &loginAfter); err != nil {
		// The reuse response is an error envelope; use the rotated cookie for logout.
	}
	resp, body = integrationPost(t, srv.URL, "/api/v1/auth/logout", nil, login.AccessToken, refreshed[0].Value)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d, body = %s", resp.StatusCode, body)
	}

	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM auth.outbox_events WHERE event_type = 'user.registered'`).Scan(&count); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if count < 1 {
		t.Fatalf("user.registered outbox count = %d", count)
	}

	resp, body = integrationGet(t, srv.URL, "/.well-known/jwks.json", "")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"kid":"integration"`) {
		t.Fatalf("jwks status = %d, body = %s", resp.StatusCode, body)
	}
}
