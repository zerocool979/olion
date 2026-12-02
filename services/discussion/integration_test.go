//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"github.com/zerocool979/olion/pkg/server"
)

func testDSN(t *testing.T, key string) string {
	t.Helper()
	dsn := os.Getenv(key)
	if dsn == "" {
		t.Skipf("%s belum disetel", key)
	}
	return dsn
}

func testLogger() *logx.Logger {
	return logx.New(logx.Config{Service: "discussion-integration", Level: logx.LevelError, Output: os.Stderr})
}

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func signedToken(t *testing.T, key *rsa.PrivateKey, role, userID string) string {
	t.Helper()
	now := time.Now().UTC()
	claims := authn.Claims{
		Role:            role,
		PseudonymID:     uuid.NewString(),
		PseudonymHandle: "integration",
		ActorRef:        "act_" + strings.Repeat("a", 26),
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "olion-auth",
			Audience:  jwt.ClaimStrings{"olion-api"},
			Subject:   userID,
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(now.Add(-time.Minute)),
			ID:        uuid.NewString(),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "integration"
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return signed
}

type apiEnvelope struct {
	Data  json.RawMessage `json:"data"`
	Meta  json.RawMessage `json:"meta"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func apiCall(t *testing.T, base, method, path, token, internalKey string, body any) (*http.Response, apiEnvelope) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if internalKey != "" {
		req.Header.Set("X-Internal-Key", internalKey)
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
	var envelope apiEnvelope
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &envelope); err != nil {
			t.Fatalf("decode envelope %q: %v", payload, err)
		}
	}
	return resp, envelope
}

func TestDiscussionIntegrationCRUDVotesAndVisibility(t *testing.T) {
	dsn := testDSN(t, "TEST_DISCUSSION_DATABASE_URL")
	logger := testLogger()
	defer logger.Close()
	ctx := context.Background()
	pool, err := db.Open(ctx, db.Options{DSN: dsn, MaxConns: 10, AppName: "discussion-integration"})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer pool.Close()

	cfg := Config{
		DBDSN: dsn, AppEnv: "test", Issuer: "olion-auth", Audience: "olion-api",
		InternalKey: strings.Repeat("k", 40),
	}
	key := testKey(t)
	writer, err := outbox.NewWriter("discussion.outbox_events")
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	store := NewStore(pool)
	svc := NewService(cfg, store, writer, logger)
	handler := NewHandler(cfg, svc, logger)
	verifier := authn.NewLocalVerifier("integration", &key.PublicKey, cfg.Issuer, cfg.Audience)

	public := httptest.NewServer(server.PublicHandler(handler.Router(verifier)))
	defer public.Close()
	internal := httptest.NewServer(server.PublicHandler(handler.InternalRouter()))
	defer internal.Close()

	var categoryID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM discussion.categories ORDER BY slug LIMIT 1`).Scan(&categoryID); err != nil {
		t.Fatalf("seed category missing: %v", err)
	}

	userToken := signedToken(t, key, authn.RoleUser, uuid.NewString())
	moderatorToken := signedToken(t, key, authn.RoleModerator, uuid.NewString())

	resp, envelope := apiCall(t, public.URL, http.MethodGet, "/api/v1/categories", "", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("categories status = %d", resp.StatusCode)
	}

	resp, envelope = apiCall(t, public.URL, http.MethodPost, "/api/v1/discussions", userToken, "", map[string]any{
		"category_id": categoryID,
		"title":       "Integrasi diskusi OLION",
		"content":     "Konten diskusi untuk pengujian integrasi backend.",
		"mode":        "INFORMATIF",
		"discipline":  "AKADEMIK",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create discussion status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	var discussion struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(envelope.Data, &discussion); err != nil {
		t.Fatalf("decode discussion: %v", err)
	}

	resp, envelope = apiCall(t, public.URL, http.MethodPost, "/api/v1/discussions/"+discussion.ID+"/comments", userToken, "", map[string]any{
		"content": "Komentar tingkat pertama.",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create comment status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	var comment struct {
		ID     string  `json:"id"`
		Depth  int     `json:"depth"`
		Parent *string `json:"parent_id"`
	}
	if err := json.Unmarshal(envelope.Data, &comment); err != nil {
		t.Fatalf("decode comment: %v", err)
	}
	if comment.Depth != 1 || comment.Parent != nil {
		t.Fatalf("top-level comment depth/parent = %d/%v, want 1/<nil>", comment.Depth, comment.Parent)
	}

	resp, envelope = apiCall(t, public.URL, http.MethodPost, "/api/v1/discussions/"+discussion.ID+"/comments", userToken, "", map[string]any{
		"content":   "Balasan tingkat kedua.",
		"parent_id": comment.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("reply status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	var reply struct {
		ID    string `json:"id"`
		Depth int    `json:"depth"`
	}
	if err := json.Unmarshal(envelope.Data, &reply); err != nil {
		t.Fatalf("decode reply: %v", err)
	}
	if reply.Depth != 2 {
		t.Fatalf("reply depth = %d, want 2", reply.Depth)
	}

	resp, envelope = apiCall(t, public.URL, http.MethodPost, "/api/v1/discussions/"+discussion.ID+"/comments", userToken, "", map[string]any{
		"content":   "Balalan yang harus diratakan.",
		"parent_id": reply.ID,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("third-level reply status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	var flattened struct {
		Depth  int     `json:"depth"`
		Parent *string `json:"parent_id"`
	}
	if err := json.Unmarshal(envelope.Data, &flattened); err != nil {
		t.Fatalf("decode flattened: %v", err)
	}
	if flattened.Depth != 2 || flattened.Parent == nil || *flattened.Parent != comment.ID {
		t.Fatalf("flattened reply = %+v, want depth 2 under top-level comment %s", flattened, comment.ID)
	}

	otherToken := signedToken(t, key, authn.RoleUser, uuid.NewString())
	resp, envelope = apiCall(t, public.URL, http.MethodPatch, "/api/v1/comments/"+comment.ID, otherToken, "", map[string]any{
		"content": "Upaya mengubah komentar orang lain.",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-owner comment update status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}

	for i, value := range []int{1, 1, 0, 0} {
		resp, envelope = apiCall(t, public.URL, http.MethodPut, "/api/v1/discussions/"+discussion.ID+"/vote", userToken, "", map[string]any{"value": value})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("vote %d status = %d, error = %+v", i, resp.StatusCode, envelope.Error)
		}
		var result struct {
			Value int `json:"value"`
			Score int `json:"score"`
		}
		if err := json.Unmarshal(envelope.Data, &result); err != nil {
			t.Fatalf("decode vote: %v", err)
		}
		wantScore := 0
		if value == 1 && i < 2 {
			wantScore = 1
		}
		if result.Score != wantScore || result.Value != value {
			t.Fatalf("vote %d result = %+v, want value=%d score=%d", i, result, value, wantScore)
		}
	}

	resp, envelope = apiCall(t, internal.URL, http.MethodGet, "/internal/v1/content/DISCUSSION/"+discussion.ID, "", cfg.InternalKey, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("internal content status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	var snapshot struct {
		AuthorRef string `json:"author_ref"`
		Excerpt   string `json:"excerpt"`
		IsHidden  bool   `json:"is_hidden"`
	}
	if err := json.Unmarshal(envelope.Data, &snapshot); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if snapshot.AuthorRef == "" || snapshot.Excerpt == "" {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	actionID := uuid.NewString()
	resp, envelope = apiCall(t, internal.URL, http.MethodPut, "/internal/v1/content/DISCUSSION/"+discussion.ID+"/visibility", "", cfg.InternalKey, map[string]any{
		"hidden": true, "action_id": actionID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("internal visibility status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	resp, envelope = apiCall(t, internal.URL, http.MethodPut, "/internal/v1/content/DISCUSSION/"+discussion.ID+"/visibility", "", cfg.InternalKey, map[string]any{
		"hidden": true, "action_id": actionID,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent visibility status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}

	resp, _ = apiCall(t, public.URL, http.MethodGet, "/api/v1/discussions/"+discussion.ID, userToken, "", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden discussion for user status = %d", resp.StatusCode)
	}
	resp, envelope = apiCall(t, public.URL, http.MethodGet, "/api/v1/discussions?visibility=hidden", moderatorToken, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hidden list status = %d, error = %+v", resp.StatusCode, envelope.Error)
	}
	if !bytes.Contains(envelope.Data, []byte(discussion.ID)) {
		t.Fatalf("hidden list does not contain discussion: %s", envelope.Data)
	}

	var outboxCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM discussion.outbox_events WHERE event_type = 'discussion.created'`).Scan(&outboxCount); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if outboxCount < 1 {
		t.Fatalf("discussion.created outbox count = %d", outboxCount)
	}
}
