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
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/db"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/outbox"
	"github.com/zerocool979/olion/pkg/server"
)

const (
	integrationIssuer   = "olion-auth"
	integrationAudience = "olion-api"
	integrationKeyID    = "moderation-integration"
)

// integrationDSN prefers an explicit test DSN but falls back to the documented
// local container DSNs so the suite can be run with a single docker command.
func integrationDSN(t *testing.T, env string, fallback string) string {
	t.Helper()
	if value := os.Getenv(env); value != "" {
		return value
	}
	return fallback
}

func moderationTestDSN(t *testing.T) string {
	return integrationDSN(t, "TEST_MODERATION_DATABASE_URL",
		"postgres://moderation_svc:modpass@olion-postgres:5432/olion_ops?sslmode=disable")
}

func moderationAdminDSN(t *testing.T) string {
	return integrationDSN(t, "TEST_ADMIN_DATABASE_URL",
		"postgres://postgres:postgres@olion-postgres:5432/olion_ops?sslmode=disable")
}

func moderationLogger() *logx.Logger {
	return logx.New(logx.Config{Service: "moderation-integration", Level: logx.LevelError, Output: io.Discard})
}

type integrationEnvelope struct {
	Data  json.RawMessage `json:"data"`
	Meta  json.RawMessage `json:"meta"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details []struct {
			Field string `json:"field"`
			Issue string `json:"issue"`
		} `json:"details"`
	} `json:"error"`
}

type integrationToken struct {
	raw         string
	userID      string
	actorRef    string
	pseudonymID string
}

func signedIntegrationToken(t *testing.T, key *rsa.PrivateKey, role string) integrationToken {
	t.Helper()
	letter := "u"
	switch role {
	case authn.RoleModerator:
		letter = "m"
	case authn.RoleAdmin:
		letter = "d"
	}
	id := integrationToken{
		userID:      uuid.NewString(),
		actorRef:    "act_" + strings.Repeat(letter, 26),
		pseudonymID: uuid.NewString(),
	}
	claims := authn.Claims{
		Role:            role,
		PseudonymID:     id.pseudonymID,
		PseudonymHandle: "integration",
		ActorRef:        id.actorRef,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    integrationIssuer,
			Audience:  jwt.ClaimStrings{integrationAudience},
			Subject:   id.userID,
			ExpiresAt: jwt.NewNumericDate(time.Now().UTC().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now().UTC().Add(-time.Minute)),
			ID:        uuid.NewString(),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = integrationKeyID
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("sign %s token: %v", role, err)
	}
	id.raw = signed
	return id
}

func modAPICall(t *testing.T, base, method, path, token string, body any) (int, integrationEnvelope) {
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var decoded integrationEnvelope
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatalf("decode response %q: %v", payload, err)
		}
	}
	return resp.StatusCode, decoded
}

type discussionPutCall struct {
	targetType string
	targetID   string
	hidden     bool
	actionID   string
	failed     bool
}

// fakeDiscussion serves exactly the two internal endpoints the moderation
// service is allowed to call, and checks the shared internal key.
type fakeDiscussion struct {
	t       *testing.T
	server  *httptest.Server
	key     string
	mu      sync.Mutex
	gets    []string
	puts    []discussionPutCall
	failPut bool
	missing map[string]bool
}

func newFakeDiscussion(t *testing.T, key string) *fakeDiscussion {
	t.Helper()
	f := &fakeDiscussion{t: t, key: key, missing: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/content/{target_type}/{target_id}", f.snapshot)
	mux.HandleFunc("PUT /internal/v1/content/{target_type}/{target_id}/visibility", f.visibility)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeDiscussion) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (f *fakeDiscussion) authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Internal-Key") != f.key {
		f.writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{"code": "UNAUTHENTICATED", "message": "internal key diperlukan"},
		})
		return false
	}
	return true
}

func (f *fakeDiscussion) snapshot(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	targetType, targetID := r.PathValue("target_type"), r.PathValue("target_id")
	f.mu.Lock()
	f.gets = append(f.gets, targetType+"/"+targetID)
	missing := f.missing[targetID]
	f.mu.Unlock()
	if missing {
		f.writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"code": "NOT_FOUND", "message": "konten tidak ditemukan"},
		})
		return
	}
	f.writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"target_type": targetType,
		"target_id":   targetID,
		"author_ref":  "act_" + strings.Repeat("a", 26),
		"excerpt":     "Konten diskusi untuk pengujian integrasi moderasi.",
		"is_hidden":   false,
	}})
}

func (f *fakeDiscussion) visibility(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	var req struct {
		Hidden   bool   `json:"hidden"`
		ActionID string `json:"action_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		f.writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"code": "BAD_REQUEST", "message": err.Error()},
		})
		return
	}
	call := discussionPutCall{
		targetType: r.PathValue("target_type"), targetID: r.PathValue("target_id"),
		hidden: req.Hidden, actionID: req.ActionID,
	}
	f.mu.Lock()
	call.failed = f.failPut
	f.puts = append(f.puts, call)
	f.mu.Unlock()
	if call.failed {
		f.writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": map[string]any{"code": "UPSTREAM_FAIL", "message": "disengaja gagal"},
		})
		return
	}
	f.writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{"ok": true}})
}

func (f *fakeDiscussion) setFailPut(fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failPut = fail
}

func (f *fakeDiscussion) putCalls() []discussionPutCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]discussionPutCall(nil), f.puts...)
}

func (f *fakeDiscussion) getCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.gets...)
}

type moderationHarness struct {
	t        *testing.T
	public   *httptest.Server
	discuss  *fakeDiscussion
	store    *Store
	admin    *pgxpool.Pool
	modPool  *pgxpool.Pool
	user     integrationToken
	mod      integrationToken
	adminTok integrationToken

	mu           sync.Mutex
	reportIDs    []string
	targetIDs    []string
	aggregateIDs []string
}

func newModerationHarness(t *testing.T) *moderationHarness {
	t.Helper()
	ctx := context.Background()
	modDSN := moderationTestDSN(t)
	adminDSN := moderationAdminDSN(t)

	modPool, err := db.Open(ctx, db.Options{DSN: modDSN, MaxConns: 5, AppName: "moderation-integration"})
	if err != nil {
		t.Fatalf("open moderation pool: %v", err)
	}
	adminPool, err := db.Open(ctx, db.Options{DSN: adminDSN, MaxConns: 5, AppName: "moderation-integration-admin"})
	if err != nil {
		modPool.Close()
		t.Fatalf("open admin pool: %v", err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	internalKey := strings.Repeat("i", 40)
	cfg := Config{
		DBDSN: modDSN, AppEnv: "test", Issuer: integrationIssuer, Audience: integrationAudience,
		InternalKey: internalKey, DiscussionTimeout: 3 * time.Second,
	}
	fake := newFakeDiscussion(t, internalKey)
	cfg.DiscussionURL = fake.server.URL

	writer, err := outbox.NewWriter("moderation.outbox_events")
	if err != nil {
		t.Fatalf("new outbox writer: %v", err)
	}
	logger := moderationLogger()
	t.Cleanup(logger.Close)
	store := NewStore(modPool)
	svc := NewService(cfg, store, NewDiscussionClient(cfg.DiscussionURL, cfg.InternalKey, cfg.DiscussionTimeout), writer, logger)
	handler := NewHandler(cfg, svc, logger)
	verifier := authn.NewLocalVerifier(integrationKeyID, &key.PublicKey, cfg.Issuer, cfg.Audience)
	public := httptest.NewServer(server.PublicHandler(handler.Router(verifier)))

	h := &moderationHarness{
		t: t, public: public, discuss: fake, store: store,
		admin: adminPool, modPool: modPool,
		user: signedIntegrationToken(t, key, authn.RoleUser),
		mod:  signedIntegrationToken(t, key, authn.RoleModerator),
	}
	h.adminTok = signedIntegrationToken(t, key, authn.RoleAdmin)
	t.Cleanup(func() {
		public.Close()
		h.cleanup()
		modPool.Close()
		adminPool.Close()
	})
	return h
}

func (h *moderationHarness) track(reportID, targetID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reportIDs = append(h.reportIDs, reportID)
	h.targetIDs = append(h.targetIDs, targetID)
	h.aggregateIDs = append(h.aggregateIDs, reportID)
}

func (h *moderationHarness) trackTargets(ids ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.targetIDs = append(h.targetIDs, ids...)
}

func (h *moderationHarness) trackAction(actionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.aggregateIDs = append(h.aggregateIDs, actionID)
}

func (h *moderationHarness) cleanup() {
	h.mu.Lock()
	reports := append([]string(nil), h.reportIDs...)
	targets := append([]string(nil), h.targetIDs...)
	aggregates := append([]string(nil), h.aggregateIDs...)
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if len(aggregates) > 0 {
		tag, err := h.admin.Exec(ctx, `DELETE FROM moderation.outbox_events WHERE aggregate_id = ANY($1::text[])`, aggregates)
		h.t.Logf("cleanup outbox: deleted=%d err=%v ids=%v", tag.RowsAffected(), err, aggregates)
	}
	if len(targets) > 0 {
		tag, err := h.admin.Exec(ctx, `DELETE FROM moderation.moderation_actions WHERE target_id::text = ANY($1::text[])`, targets)
		h.t.Logf("cleanup actions: deleted=%d err=%v ids=%v", tag.RowsAffected(), err, targets)
	}
	if len(reports) > 0 {
		tag, err := h.admin.Exec(ctx, `DELETE FROM moderation.reports WHERE id::text = ANY($1::text[])`, reports)
		h.t.Logf("cleanup reports: deleted=%d err=%v ids=%v", tag.RowsAffected(), err, reports)
	}
}

func (h *moderationHarness) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := h.admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func (h *moderationHarness) createReport(t *testing.T, targetType, targetID, reason string) string {
	t.Helper()
	status, env := modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/reports", h.user.raw, map[string]any{
		"target_type": targetType, "target_id": targetID, "reason_code": reason,
	})
	if status != http.StatusCreated {
		t.Fatalf("create report status = %d, error = %+v", status, env.Error)
	}
	var report struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(env.Data, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	h.track(report.ID, targetID)
	return report.ID
}

type moderationReportDTO struct {
	ID            string  `json:"id"`
	TargetType    string  `json:"target_type"`
	TargetID      string  `json:"target_id"`
	TargetExcerpt string  `json:"target_excerpt"`
	ReasonCode    string  `json:"reason_code"`
	Detail        *string `json:"detail"`
	Status        string  `json:"status"`
	ResolvedAt    *string `json:"resolved_at"`
}

type moderationActionDTO struct {
	ID         string  `json:"id"`
	ActionType string  `json:"action_type"`
	TargetType string  `json:"target_type"`
	TargetID   string  `json:"target_id"`
	ReportID   *string `json:"report_id"`
	ReasonCode *string `json:"reason_code"`
	Moderator  struct {
		PseudonymID string `json:"pseudonym_id"`
		Handle      string `json:"handle"`
	} `json:"moderator"`
}

func assertErrorCode(t *testing.T, status int, env integrationEnvelope, wantStatus int, wantCode string) {
	t.Helper()
	if status != wantStatus {
		t.Fatalf("status = %d, want %d (error=%+v)", status, wantStatus, env.Error)
	}
	if env.Error == nil || env.Error.Code != wantCode {
		t.Fatalf("error = %+v, want code %s", env.Error, wantCode)
	}
}

func TestModerationIntegrationReportQueueAndAuthorization(t *testing.T) {
	h := newModerationHarness(t)
	targetID := uuid.NewString()

	detail := "Laporan integrasi."
	status, env := modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/reports", h.user.raw, map[string]any{
		"target_type": "DISCUSSION", "target_id": targetID, "reason_code": "spam", "detail": detail,
	})
	if status != http.StatusCreated {
		t.Fatalf("create report status = %d, error = %+v", status, env.Error)
	}
	var report moderationReportDTO
	if err := json.Unmarshal(env.Data, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.ID == "" || report.TargetID != targetID || report.TargetType != "DISCUSSION" {
		t.Fatalf("report = %+v", report)
	}
	if report.ReasonCode != "SPAM" || report.Status != "PENDING" || report.TargetExcerpt == "" {
		t.Fatalf("report fields = %+v", report)
	}
	if report.Detail == nil || *report.Detail != detail || report.ResolvedAt != nil {
		t.Fatalf("report detail/resolved = %+v", report)
	}
	if bytes.Contains(env.Data, []byte("reporter_id")) || bytes.Contains(env.Data, []byte(h.user.userID)) {
		t.Fatalf("reporter identity leaked in response: %s", env.Data)
	}
	h.track(report.ID, targetID)

	var reporterID, reporterRef string
	if err := h.admin.QueryRow(context.Background(),
		`SELECT reporter_id::text, reporter_ref FROM moderation.reports WHERE id::text = $1`, report.ID,
	).Scan(&reporterID, &reporterRef); err != nil {
		t.Fatalf("query report row: %v", err)
	}
	if reporterID != h.user.userID || reporterRef != h.user.actorRef {
		t.Fatalf("reporter = %s/%s, want %s/%s", reporterID, reporterRef, h.user.userID, h.user.actorRef)
	}
	if got := h.count(t, `SELECT count(*) FROM moderation.outbox_events WHERE aggregate_id = $1 AND event_type = 'report.submitted'`, report.ID); got != 1 {
		t.Fatalf("report.submitted events = %d, want 1", got)
	}
	if gets := h.discuss.getCalls(); len(gets) == 0 || gets[0] != "DISCUSSION/"+targetID {
		t.Fatalf("discussion GET calls = %v, want DISCUSSION/%s", gets, targetID)
	}

	// Duplicate pending report is rejected by the unique partial index.
	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/reports", h.user.raw, map[string]any{
		"target_type": "DISCUSSION", "target_id": targetID, "reason_code": "SPAM",
	})
	assertErrorCode(t, status, env, http.StatusConflict, "DUPLICATE_REPORT")

	// Invalid reason codes produce a contract-shaped validation error.
	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/reports", h.user.raw, map[string]any{
		"target_type": "DISCUSSION", "target_id": uuid.NewString(), "reason_code": "NOT_A_REASON",
	})
	assertErrorCode(t, status, env, http.StatusUnprocessableEntity, "VALIDATION_FAILED")
	foundReasonField := false
	if env.Error != nil {
		for _, d := range env.Error.Details {
			if d.Field == "reason_code" {
				foundReasonField = true
			}
		}
	}
	if !foundReasonField {
		t.Fatalf("validation details = %+v", env.Error)
	}

	// Queue and detail are available to moderator and admin, never to USER.
	for _, token := range []integrationToken{h.mod, h.adminTok} {
		status, env = modAPICall(t, h.public.URL, http.MethodGet, "/api/v1/moderation/reports?status=PENDING", token.raw, nil)
		if status != http.StatusOK || !bytes.Contains(env.Data, []byte(report.ID)) || len(env.Meta) == 0 {
			t.Fatalf("queue status=%d data=%s meta=%s", status, env.Data, env.Meta)
		}
		status, env = modAPICall(t, h.public.URL, http.MethodGet, "/api/v1/moderation/reports/"+report.ID, token.raw, nil)
		if status != http.StatusOK {
			t.Fatalf("detail status = %d, error = %+v", status, env.Error)
		}
		status, _ = modAPICall(t, h.public.URL, http.MethodGet, "/api/v1/moderation/actions", token.raw, nil)
		if status != http.StatusOK {
			t.Fatalf("actions status = %d", status)
		}
	}
	for _, path := range []string{
		"/api/v1/moderation/reports", "/api/v1/moderation/reports/" + report.ID,
		"/api/v1/moderation/actions",
	} {
		status, env = modAPICall(t, h.public.URL, http.MethodGet, path, h.user.raw, nil)
		assertErrorCode(t, status, env, http.StatusForbidden, "FORBIDDEN")
	}

	status, env = modAPICall(t, h.public.URL, http.MethodGet, "/api/v1/moderation/reports?status=BAD", h.mod.raw, nil)
	assertErrorCode(t, status, env, http.StatusUnprocessableEntity, "VALIDATION_FAILED")

	// Internal endpoints reject a wrong key and reject unknown routes.
	wrongReq, err := http.NewRequest(http.MethodGet, h.discuss.server.URL+"/internal/v1/content/DISCUSSION/"+targetID, nil)
	if err != nil {
		t.Fatalf("new internal request: %v", err)
	}
	wrongReq.Header.Set("X-Internal-Key", "wrong-key")
	wrongResp, err := http.DefaultClient.Do(wrongReq)
	if err != nil {
		t.Fatalf("internal request: %v", err)
	}
	wrongResp.Body.Close()
	if wrongResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong internal key status = %d", wrongResp.StatusCode)
	}
	unknownResp, err := http.Get(h.discuss.server.URL + "/internal/v1/other")
	if err != nil {
		t.Fatalf("unknown internal route: %v", err)
	}
	unknownResp.Body.Close()
	if unknownResp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown internal route status = %d", unknownResp.StatusCode)
	}
}

func TestModerationIntegrationActionsAndResolution(t *testing.T) {
	h := newModerationHarness(t)
	targetID := uuid.NewString()
	h.trackTargets(targetID)

	h.discuss.setFailPut(true)
	status, env := modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/actions", h.mod.raw, map[string]any{
		"action_type": "HIDE", "target_type": "DISCUSSION", "target_id": targetID, "reason_code": "SPAM",
	})
	assertErrorCode(t, status, env, http.StatusBadGateway, "UPSTREAM_UNAVAILABLE")
	if got := h.count(t, `SELECT count(*) FROM moderation.moderation_actions WHERE target_id::text = $1`, targetID); got != 0 {
		t.Fatalf("audit rows after failed PUT = %d, want 0", got)
	}
	if got := h.count(t, `SELECT count(*) FROM moderation.outbox_events WHERE payload->>'target_id' = $1`, targetID); got != 0 {
		t.Fatalf("outbox events after failed PUT = %d, want 0", got)
	}

	h.discuss.setFailPut(false)
	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/actions", h.mod.raw, map[string]any{
		"action_type": "HIDE", "target_type": "DISCUSSION", "target_id": targetID,
		"reason_code": "HARASSMENT", "note": "melanggar pedoman",
	})
	if status != http.StatusCreated {
		t.Fatalf("hide status = %d, error = %+v", status, env.Error)
	}
	var hidden moderationActionDTO
	if err := json.Unmarshal(env.Data, &hidden); err != nil {
		t.Fatalf("decode hide action: %v", err)
	}
	if hidden.ActionType != "HIDE" || hidden.TargetID != targetID || hidden.ReasonCode == nil || *hidden.ReasonCode != "HARASSMENT" {
		t.Fatalf("hide action = %+v", hidden)
	}
	if hidden.Moderator.Handle != "integration" || hidden.Moderator.PseudonymID != h.mod.pseudonymID {
		t.Fatalf("moderator DTO = %+v", hidden.Moderator)
	}
	h.trackAction(hidden.ID)
	if got := h.count(t, `SELECT count(*) FROM moderation.moderation_actions WHERE target_id::text = $1`, targetID); got != 1 {
		t.Fatalf("audit rows after successful hide = %d, want 1", got)
	}
	if got := h.count(t, `SELECT count(*) FROM moderation.outbox_events WHERE aggregate_id = $1 AND event_type = 'moderation.action_recorded'`, hidden.ID); got != 1 {
		t.Fatalf("action events = %d, want 1", got)
	}

	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/actions", h.mod.raw, map[string]any{
		"action_type": "UNHIDE", "target_type": "DISCUSSION", "target_id": targetID, "reason_code": "OTHER",
	})
	if status != http.StatusCreated {
		t.Fatalf("unhide status = %d, error = %+v", status, env.Error)
	}
	var unhidden moderationActionDTO
	if err := json.Unmarshal(env.Data, &unhidden); err != nil {
		t.Fatalf("decode unhide action: %v", err)
	}
	if unhidden.ID == hidden.ID || unhidden.ActionType != "UNHIDE" {
		t.Fatalf("unhide action = %+v", unhidden)
	}
	h.trackAction(unhidden.ID)

	puts := h.discuss.putCalls()
	if len(puts) != 3 {
		t.Fatalf("discussion PUT calls = %d, want 3 (one forced failure, hide, unhide)", len(puts))
	}
	if !puts[0].failed || puts[0].hidden != true {
		t.Fatalf("first PUT should be the forced failure: %+v", puts[0])
	}
	if puts[1].failed || puts[1].hidden != true || puts[1].actionID != hidden.ID ||
		puts[2].failed || puts[2].hidden != false || puts[2].actionID != unhidden.ID {
		t.Fatalf("discussion PUT calls = %+v", puts)
	}

	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/actions", h.mod.raw, map[string]any{
		"action_type": "HIDE", "target_type": "DISCUSSION", "target_id": uuid.NewString(), "reason_code": "INVALID",
	})
	assertErrorCode(t, status, env, http.StatusUnprocessableEntity, "VALIDATION_FAILED")

	// Resolution: ACTION_TAKEN and DISMISSED both append an audit action.
	resolveTarget := uuid.NewString()
	reportID := h.createReport(t, "DISCUSSION", resolveTarget, "SPAM")
	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/reports/"+reportID+"/resolve", h.adminTok.raw, map[string]any{
		"resolution": "ACTION_TAKEN", "note": "tindakan diambil",
	})
	if status != http.StatusOK {
		t.Fatalf("resolve status = %d, error = %+v", status, env.Error)
	}
	var resolved struct {
		Report moderationReportDTO `json:"report"`
		Action moderationActionDTO `json:"action"`
	}
	if err := json.Unmarshal(env.Data, &resolved); err != nil {
		t.Fatalf("decode resolve: %v", err)
	}
	if resolved.Report.Status != "RESOLVED" || resolved.Report.ResolvedAt == nil {
		t.Fatalf("resolved report = %+v", resolved.Report)
	}
	if resolved.Action.ActionType != "RESOLVE_REPORT" || resolved.Action.ReportID == nil || *resolved.Action.ReportID != reportID {
		t.Fatalf("resolve action = %+v", resolved.Action)
	}
	h.trackAction(resolved.Action.ID)

	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/reports/"+reportID+"/resolve", h.mod.raw, map[string]any{
		"resolution": "DISMISSED",
	})
	assertErrorCode(t, status, env, http.StatusConflict, "ALREADY_RESOLVED")

	dismissTarget := uuid.NewString()
	dismissReportID := h.createReport(t, "COMMENT", dismissTarget, "HATE")
	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/reports/"+dismissReportID+"/resolve", h.mod.raw, map[string]any{
		"resolution": "DISMISSED",
	})
	if status != http.StatusOK {
		t.Fatalf("dismiss status = %d, error = %+v", status, env.Error)
	}
	var dismissed struct {
		Report moderationReportDTO `json:"report"`
		Action moderationActionDTO `json:"action"`
	}
	if err := json.Unmarshal(env.Data, &dismissed); err != nil {
		t.Fatalf("decode dismiss: %v", err)
	}
	if dismissed.Report.Status != "DISMISSED" || dismissed.Action.ActionType != "DISMISS_REPORT" {
		t.Fatalf("dismissed = %+v", dismissed)
	}
	h.trackAction(dismissed.Action.ID)

	status, env = modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/reports/"+dismissReportID+"/resolve", h.mod.raw, map[string]any{
		"resolution": "NOPE",
	})
	assertErrorCode(t, status, env, http.StatusUnprocessableEntity, "VALIDATION_FAILED")
}

// TestModerationIntegrationActionIDUniqueConstraint verifies the storage-layer
// idempotency guarantee: replaying the same action/event identity cannot
// append a second audit row or outbox event.
func TestModerationIntegrationActionIDUniqueConstraint(t *testing.T) {
	h := newModerationHarness(t)
	targetID := uuid.NewString()
	h.trackTargets(targetID)
	actionID := uuid.NewString()
	moderatorID := uuid.NewString()

	action := Action{
		ID: actionID, ActionType: "HIDE", TargetType: "DISCUSSION", TargetID: targetID,
		ModeratorID: moderatorID, ModeratorRef: h.mod.actorRef,
		ModeratorPseudonymID: h.mod.pseudonymID, ModeratorHandle: "integration",
		CreatedAt: time.Now().UTC(),
	}
	insert := func() error {
		return h.store.WithTx(context.Background(), func(tx pgx.Tx) error {
			return h.store.InsertAction(context.Background(), tx, action)
		})
	}
	if err := insert(); err != nil {
		t.Fatalf("insert action: %v", err)
	}
	err := insert()
	if err == nil || !IsUniqueViolation(err, "") {
		t.Fatalf("duplicate action id error = %v, want unique violation", err)
	}
	if got := h.count(t, `SELECT count(*) FROM moderation.moderation_actions WHERE id::text = $1`, actionID); got != 1 {
		t.Fatalf("audit rows for action id = %d, want 1", got)
	}

	event, err := outbox.Build("moderation.action_recorded", outbox.ProducerModeration, "moderation_action",
		actionID, h.mod.actorRef, strings.Repeat("c", 32), map[string]any{"action_id": actionID}, time.Now().UTC())
	if err != nil {
		t.Fatalf("build event: %v", err)
	}
	writer, err := outbox.NewWriter("moderation.outbox_events")
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	write := func() error {
		return h.store.WithTx(context.Background(), func(tx pgx.Tx) error {
			return writer.Write(context.Background(), tx, event)
		})
	}
	if err := write(); err != nil {
		t.Fatalf("write event: %v", err)
	}
	err = write()
	if err == nil || !IsUniqueViolation(err, "") {
		t.Fatalf("duplicate event id error = %v, want unique violation", err)
	}
	if got := h.count(t, `SELECT count(*) FROM moderation.outbox_events WHERE event_id::text = $1`, event.EventID); got != 1 {
		t.Fatalf("outbox rows for event id = %d, want 1", got)
	}
	h.trackAction(actionID)
	h.trackAction(event.EventID)
}

// TestModerationIntegrationActionIdempotencyByActionID exercises the intended
// end-to-end contract: replaying a moderation action with the same action_id
// must not create a second audit row or outbox event.
func TestModerationIntegrationActionIdempotencyByActionID(t *testing.T) {
	h := newModerationHarness(t)
	targetID := uuid.NewString()
	actionID := uuid.NewString()
	h.trackTargets(targetID)
	h.trackAction(actionID)
	body := map[string]any{
		"action_type": "HIDE", "target_type": "DISCUSSION", "target_id": targetID,
		"reason_code": "SPAM", "action_id": actionID,
	}
	firstStatus, firstEnv := modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/actions", h.mod.raw, body)
	if firstStatus != http.StatusCreated {
		t.Fatalf("first action status = %d, error = %+v", firstStatus, firstEnv.Error)
	}
	var first moderationActionDTO
	if err := json.Unmarshal(firstEnv.Data, &first); err != nil {
		t.Fatalf("decode first action: %v", err)
	}
	if first.ID != actionID {
		t.Fatalf("action id = %s, want supplied idempotency key %s", first.ID, actionID)
	}
	h.trackAction(first.ID)

	secondStatus, secondEnv := modAPICall(t, h.public.URL, http.MethodPost, "/api/v1/moderation/actions", h.mod.raw, body)
	if secondStatus != http.StatusCreated {
		t.Fatalf("second action status = %d, error = %+v", secondStatus, secondEnv.Error)
	}
	var second moderationActionDTO
	if err := json.Unmarshal(secondEnv.Data, &second); err != nil {
		t.Fatalf("decode second action: %v", err)
	}
	if second.ID != actionID {
		t.Fatalf("replay returned action id %s, want %s", second.ID, actionID)
	}
	h.trackAction(second.ID)

	if got := h.count(t, `SELECT count(*) FROM moderation.moderation_actions WHERE target_id::text = $1`, targetID); got != 1 {
		t.Errorf("duplicate HIDE created %d audit rows, want 1 (action ids %s and %s)", got, first.ID, second.ID)
	}
	if got := h.count(t, `SELECT count(*) FROM moderation.outbox_events WHERE payload->>'target_id' = $1 AND event_type = 'moderation.action_recorded'`, targetID); got != 1 {
		t.Errorf("duplicate HIDE created %d outbox events, want 1", got)
	}
}
