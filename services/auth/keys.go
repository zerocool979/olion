package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/zerocool979/olion/pkg/authn"
)

// Signer issues RS256 access tokens with the contract claims.
type Signer struct {
	key      *rsa.PrivateKey
	public   *rsa.PublicKey
	kid      string
	issuer   string
	audience string
	ttl      time.Duration
}

// NewSigner loads a PEM private key or generates an ephemeral development key.
func NewSigner(pemBytes []byte, kid, issuer, audience string, ttl time.Duration, allowGenerate bool) (*Signer, error) {
	var key *rsa.PrivateKey
	if len(pemBytes) == 0 {
		if !allowGenerate {
			return nil, errors.New("private key wajib tersedia")
		}
		generated, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("membuat RSA key sementara: %w", err)
		}
		key = generated
	} else {
		parsed, err := parsePrivateKey(pemBytes)
		if err != nil {
			return nil, err
		}
		key = parsed
	}
	return &Signer{key: key, public: &key.PublicKey, kid: kid, issuer: issuer, audience: audience, ttl: ttl}, nil
}

func parsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("private key bukan PEM yang valid")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("private key bukan RSA")
	}
	return key, nil
}

// Sign creates an access token for the user and active pseudonym.
func (s *Signer) Sign(user User, p Pseudonym) (string, int, error) {
	now := time.Now().UTC()
	jti, err := uuid.NewV7()
	if err != nil {
		return "", 0, err
	}
	claims := authn.Claims{
		Role:            user.Role,
		PseudonymID:     p.ID,
		PseudonymHandle: p.Handle,
		ActorRef:        user.ActorRef,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    s.issuer,
			Subject:   user.ID,
			Audience:  jwt.ClaimStrings{s.audience},
			ExpiresAt: jwt.NewNumericDate(now.Add(s.ttl)),
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-5 * time.Second)),
			ID:        jti.String(),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = s.kid
	signed, err := token.SignedString(s.key)
	if err != nil {
		return "", 0, fmt.Errorf("menandatangani token: %w", err)
	}
	return signed, int(s.ttl.Seconds()), nil
}

// PublicKey exposes the verification key.
func (s *Signer) PublicKey() *rsa.PublicKey { return s.public }

// KeyID returns the JWT key id.
func (s *Signer) KeyID() string { return s.kid }

// JWKS returns the public JWKS document.
func (s *Signer) JWKS() map[string]any { return authn.JWKS(s.kid, s.public) }

// Verifier returns a local verifier for this signer.
func (s *Signer) Verifier() *authn.Verifier {
	return authn.NewLocalVerifier(s.kid, s.public, s.issuer, s.audience)
}
