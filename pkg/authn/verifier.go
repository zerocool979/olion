package authn

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// KeySource resolves an RSA public key by kid.
type KeySource interface {
	Key(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// LocalKeySource serves a fixed key set. The Auth Service uses it to verify
// tokens it issued without an HTTP round trip; other services use JWKS.
type LocalKeySource struct {
	Keys map[string]*rsa.PublicKey
}

func (l LocalKeySource) Key(_ context.Context, kid string) (*rsa.PublicKey, error) {
	if k, ok := l.Keys[kid]; ok {
		return k, nil
	}
	return nil, ErrUnknownKey
}

// Verifier validates RS256 access tokens.
type Verifier struct {
	keys     KeySource
	issuer   string
	audience string
	leeway   time.Duration
}

// NewVerifier creates a verifier backed by JWKS.
func NewVerifier(jwksURL, issuer, audience string) *Verifier {
	return &Verifier{
		keys:     NewJWKSProvider(jwksURL, nil),
		issuer:   issuer,
		audience: audience,
		leeway:   30 * time.Second,
	}
}

// NewVerifierWithSource creates a verifier with an explicit key source.
func NewVerifierWithSource(keys KeySource, issuer, audience string) *Verifier {
	return &Verifier{keys: keys, issuer: issuer, audience: audience, leeway: 30 * time.Second}
}

// NewLocalVerifier creates a verifier with a fixed public key.
func NewLocalVerifier(kid string, pub *rsa.PublicKey, issuer, audience string) *Verifier {
	return NewVerifierWithSource(LocalKeySource{Keys: map[string]*rsa.PublicKey{kid: pub}}, issuer, audience)
}

// Verify parses and validates a token.
func (v *Verifier) Verify(ctx context.Context, raw string) (*Claims, error) {
	claims := &Claims{}
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(v.issuer),
		jwt.WithAudience(v.audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(v.leeway),
	)
	token, err := parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, ErrUnknownKey
		}
		return v.keys.Key(ctx, kid)
	})
	if err != nil {
		return nil, err
	}
	if !token.Valid {
		return nil, errors.New("token tidak valid")
	}
	if err := validateClaims(claims); err != nil {
		return nil, err
	}
	return claims, nil
}

func validateClaims(c *Claims) error {
	if strings.TrimSpace(c.Subject) == "" {
		return errors.New("sub wajib ada")
	}
	if roleRank(c.Role) == 0 {
		return errors.New("role tidak valid")
	}
	if strings.TrimSpace(c.PseudonymID) == "" || strings.TrimSpace(c.PseudonymHandle) == "" {
		return errors.New("pid dan pn wajib ada")
	}
	if !strings.HasPrefix(c.ActorRef, "act_") || len(c.ActorRef) != 30 {
		return errors.New("aref tidak valid")
	}
	return nil
}

// IsExpired reports whether the verification error is an expiration error.
func IsExpired(err error) bool {
	return errors.Is(err, jwt.ErrTokenExpired)
}

// JWKS exposes a JWKS document for a public key. It is used by the Auth
// Service and by tests.
func JWKS(kid string, pub *rsa.PublicKey) map[string]any {
	if pub == nil {
		return map[string]any{"keys": []any{}}
	}
	return map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": kid,
			"n":   b64(pub.N.Bytes()),
			"e":   b64(bigEndianBytes(pub.E)),
		}},
	}
}

func b64(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func bigEndianBytes(v int) []byte {
	var out []byte
	for v > 0 {
		out = append([]byte{byte(v & 0xff)}, out...)
		v >>= 8
	}
	return out
}

// ParseRSAPrivateKey is a small helper used by Auth Service and tests.
func ParseRSAPrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	key, err := jwt.ParseRSAPrivateKeyFromPEM(pemBytes)
	if err != nil {
		return nil, fmt.Errorf("parse rsa private key: %w", err)
	}
	return key, nil
}
