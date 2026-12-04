package authn

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func signTestToken(t *testing.T, key *rsa.PrivateKey, kid string, claims Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	raw, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func validClaims() Claims {
	now := time.Now()
	return Claims{
		Role:            RoleModerator,
		PseudonymID:     "0192f1a4-0b31-7e52-9f10-2c4d6a8b0e13",
		PseudonymHandle: "SwiftFalcon4821",
		ActorRef:        "act_k4t7q2mxv5d3hn6zb7r2yw5c4e",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "olion-auth",
			Audience:  jwt.ClaimStrings{"olion-api"},
			Subject:   "0192f1a4-0b2d-7c11-8a3e-5d7f9e2b4c60",
			ExpiresAt: jwt.NewNumericDate(now.Add(15 * time.Minute)),
			IssuedAt:  jwt.NewNumericDate(now),
			ID:        "0192f1c3-1c44-7a22-b5c6-0f9e8d7c6b50",
		},
	}
}

func TestVerifyWithJWKSAndRole(t *testing.T) {
	key := testKey(t)
	const kid = "olion-test"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(JWKS(kid, &key.PublicKey))
	}))
	defer srv.Close()

	v := NewVerifier(srv.URL, "olion-auth", "olion-api")
	raw := signTestToken(t, key, kid, validClaims())
	claims, err := v.Verify(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Role != RoleModerator || claims.ActorRef == "" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if !HasRole(claims.Role, RoleUser) || !HasRole(claims.Role, RoleModerator) || HasRole(claims.Role, RoleAdmin) {
		t.Fatal("role hierarchy is wrong")
	}
	if !HasAnyRole(RoleAdmin, RoleModerator) || HasAnyRole(RoleExpert, RoleModerator, RoleAdmin) {
		t.Fatal("any-role check is wrong")
	}
}

func TestVerifyRejectsWrongAudienceAndExpired(t *testing.T) {
	key := testKey(t)
	const kid = "k"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(JWKS(kid, &key.PublicKey))
	}))
	defer srv.Close()
	v := NewVerifier(srv.URL, "olion-auth", "olion-api")

	c := validClaims()
	c.Audience = jwt.ClaimStrings{"other"}
	if _, err := v.Verify(context.Background(), signTestToken(t, key, kid, c)); err == nil {
		t.Fatal("wrong audience accepted")
	}

	c = validClaims()
	c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Hour))
	_, err := v.Verify(context.Background(), signTestToken(t, key, kid, c))
	if err == nil || !IsExpired(err) {
		t.Fatalf("expired token not identified: %v", err)
	}
}

func TestVerifyRejectsWrongAlgorithm(t *testing.T) {
	key := testKey(t)
	const kid = "k"
	v := NewVerifierWithSource(LocalKeySource{Keys: map[string]*rsa.PublicKey{kid: &key.PublicKey}}, "olion-auth", "olion-api")
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, validClaims())
	tok.Header["kid"] = kid
	raw, err := tok.SignedString([]byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), raw); err == nil {
		t.Fatal("HS256 token accepted by RS256 verifier")
	}
}

func TestJWKSShape(t *testing.T) {
	key := testKey(t)
	doc := JWKS("kid-1", &key.PublicKey)
	keys := doc["keys"].([]map[string]any)
	if keys[0]["kty"] != "RSA" || keys[0]["alg"] != "RS256" || keys[0]["kid"] != "kid-1" {
		t.Fatalf("unexpected jwks: %+v", doc)
	}
}

 
func TestJWKSProviderFailsClosedWhenStaleKeyRefreshFails(t *testing.T) {
	key := testKey(t)
	const kid = "stale-key"
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(JWKS(kid, &key.PublicKey))
			return
		}
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	provider := NewJWKSProvider(srv.URL, srv.Client())
	cached, err := provider.Key(context.Background(), kid)
	if err != nil || cached == nil {
		t.Fatalf("prime JWKS cache: key=%v err=%v", cached, err)
	}

	provider.mu.Lock()
	provider.ttl = -time.Second
	provider.lastTry = time.Time{}
	provider.mu.Unlock()

	refreshed, err := provider.Key(context.Background(), kid)
	if err == nil || refreshed != nil {
		t.Fatalf("stale key must not be returned after refresh failure: key=%v err=%v", refreshed, err)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("JWKS requests = %d, want 2", got)
	}
}

func TestJWKSProviderFailsClosedWhenStaleRefreshIsRateLimited(t *testing.T) {
	key := testKey(t)
	const kid = "rate-limited-key"
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_ = json.NewEncoder(w).Encode(JWKS(kid, &key.PublicKey))
	}))
	defer srv.Close()

	provider := NewJWKSProvider(srv.URL, srv.Client())
	cached, err := provider.Key(context.Background(), kid)
	if err != nil || cached == nil {
		t.Fatalf("prime JWKS cache: key=%v err=%v", cached, err)
	}

	provider.mu.Lock()
	provider.ttl = -time.Second
	provider.lastTry = time.Now()
	provider.mu.Unlock()

	refreshed, err := provider.Key(context.Background(), kid)
	if !errors.Is(err, errJWKSRefreshRateLimited) || refreshed != nil {
		t.Fatalf("rate-limited stale lookup must fail closed: key=%v err=%v", refreshed, err)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("JWKS requests = %d, want 1 (refresh throttled)", got)
	}
}
