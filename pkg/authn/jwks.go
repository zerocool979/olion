package authn

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrUnknownKey indicates that the JWKS does not contain the token kid.
var ErrUnknownKey = errors.New("unknown jwt key id")

// errJWKSRefreshRateLimited indicates that a stale cache cannot be refreshed yet.
var errJWKSRefreshRateLimited = errors.New("jwks refresh rate limited")

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type jwksDocument struct {
	Keys []jwk `json:"keys"`
}

// JWKSProvider fetches and caches the Auth Service public keys. It refreshes
// on an unknown kid, with a small rate limit to avoid hammering Auth.
type JWKSProvider struct {
	url    string
	client *http.Client
	ttl    time.Duration

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
	lastTry   time.Time
}

// NewJWKSProvider creates a provider. The URL must be the Auth Service JWKS
// endpoint.
func NewJWKSProvider(url string, client *http.Client) *JWKSProvider {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &JWKSProvider{url: url, client: client, ttl: 5 * time.Minute, keys: map[string]*rsa.PublicKey{}}
}

// Key returns a public key by kid, refreshing the cache when necessary.
func (p *JWKSProvider) Key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if kid == "" {
		return nil, ErrUnknownKey
	}
	p.mu.RLock()
	key, ok := p.keys[kid]
	fresh := time.Since(p.fetchedAt) < p.ttl
	p.mu.RUnlock()
	if ok && fresh {
		return key, nil
	}

	// Unknown key or stale cache: refresh once.
	if err := p.refresh(ctx); err != nil {
		// A stale cached key may have been revoked. Fail closed when the
		// authority cannot confirm the current JWKS; never verify with stale data.
		return nil, err
	}
	p.mu.RLock()
	key, ok = p.keys[kid]
	p.mu.RUnlock()
	if !ok {
		return nil, ErrUnknownKey
	}
	return key, nil
}

func (p *JWKSProvider) refresh(ctx context.Context) error {
	p.mu.Lock()
	if time.Since(p.lastTry) < 2*time.Second {
		p.mu.Unlock()
		return errJWKSRefreshRateLimited
	}
	p.lastTry = time.Now()
	p.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("jwks: status %d", resp.StatusCode)
	}
	var doc jwksDocument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return err
	}
	keys := make(map[string]*rsa.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if !strings.EqualFold(k.Kty, "RSA") || k.Kid == "" {
			continue
		}
		pub, err := parseJWK(k)
		if err != nil {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return errors.New("jwks: no usable RSA keys")
	}
	p.mu.Lock()
	p.keys = keys
	p.fetchedAt = time.Now()
	p.mu.Unlock()
	return nil
}

func parseJWK(k jwk) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(k.N)
	if err != nil {
		return nil, err
	}
	eb, err := base64.RawURLEncoding.DecodeString(k.E)
	if err != nil {
		return nil, err
	}
	var e int
	for _, b := range eb {
		e = e<<8 + int(b)
	}
	if len(nb) == 0 || e < 3 {
		return nil, errors.New("invalid RSA JWK")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil
}
