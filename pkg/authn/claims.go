// Package authn implements JWT RS256 verification through JWKS, the OLION
// identity claims and role-based access control helpers.
package authn

import (
	"context"
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/zerocool979/olion/pkg/httpx"
)

// Role values are frozen by the contract.
const (
	RoleUser      = "USER"
	RoleExpert    = "EXPERT"
	RoleModerator = "MODERATOR"
	RoleAdmin     = "ADMIN"
)

// Claims is the access-token payload. It intentionally contains no email,
// password or other private account data.
type Claims struct {
	Role            string `json:"role"`
	PseudonymID     string `json:"pid"`
	PseudonymHandle string `json:"pn"`
	ActorRef        string `json:"aref"`
	jwt.RegisteredClaims
}

// Identity is the authenticated caller extracted from a verified token.
type Identity struct {
	UserID          string
	Role            string
	PseudonymID     string
	PseudonymHandle string
	ActorRef        string
	TokenID         string
}

type identityKey struct{}

// WithIdentity stores the identity in a request context.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

// IdentityFromContext returns the authenticated identity, if any.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(identityKey{}).(Identity)
	return id, ok
}

// IdentityFromRequest is a convenience wrapper.
func IdentityFromRequest(r *http.Request) (Identity, bool) {
	if r == nil {
		return Identity{}, false
	}
	return IdentityFromContext(r.Context())
}

// HasRole reports whether the role satisfies the minimum role. ADMIN is a
// superuser; MODERATOR includes EXPERT and USER; EXPERT includes USER.
func HasRole(actual, minimum string) bool {
	return roleRank(actual) >= roleRank(minimum) && roleRank(minimum) > 0
}

// HasAnyRole reports whether the role is one of the listed roles. ADMIN
// always passes.
func HasAnyRole(actual string, allowed ...string) bool {
	if actual == RoleAdmin {
		return true
	}
	for _, r := range allowed {
		if actual == r {
			return true
		}
	}
	return false
}

func roleRank(role string) int {
	switch strings.ToUpper(strings.TrimSpace(role)) {
	case RoleAdmin:
		return 4
	case RoleModerator:
		return 3
	case RoleExpert:
		return 2
	case RoleUser:
		return 1
	default:
		return 0
	}
}

// BearerToken extracts a bearer token from the Authorization header.
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if h == "" {
		return ""
	}
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

// RequireAuth verifies a bearer token and stores the identity. Missing or
// invalid tokens produce a contract-shaped 401.
func RequireAuth(v *Verifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := BearerToken(r)
		if token == "" {
			httpx.WriteError(w, r, httpx.Unauthenticated("Autentikasi diperlukan."))
			return
		}
		claims, err := v.Verify(r.Context(), token)
		if err != nil {
			httpx.WriteError(w, r, mapVerifyError(err))
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), claims.Identity())))
	})
}

// OptionalAuth verifies a token when present. A present but invalid token is
// rejected instead of being silently downgraded to a guest.
func OptionalAuth(v *Verifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := BearerToken(r)
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		claims, err := v.Verify(r.Context(), token)
		if err != nil {
			httpx.WriteError(w, r, mapVerifyError(err))
			return
		}
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), claims.Identity())))
	})
}

// RequireRole enforces the minimum role on top of RequireAuth.
func RequireRole(minimum string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFromRequest(r)
		if !ok {
			httpx.WriteError(w, r, httpx.Unauthenticated("Autentikasi diperlukan."))
			return
		}
		if !HasRole(id.Role, minimum) {
			httpx.WriteError(w, r, httpx.Forbidden("Anda tidak memiliki izin untuk tindakan ini."))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireAnyRole enforces an explicit role set.
func RequireAnyRole(allowed []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := IdentityFromRequest(r)
		if !ok {
			httpx.WriteError(w, r, httpx.Unauthenticated("Autentikasi diperlukan."))
			return
		}
		if !HasAnyRole(id.Role, allowed...) {
			httpx.WriteError(w, r, httpx.Forbidden("Anda tidak memiliki izin untuk tindakan ini."))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Identity converts verified claims to the service-facing identity.
func (c *Claims) Identity() Identity {
	return Identity{
		UserID:          c.Subject,
		Role:            c.Role,
		PseudonymID:     c.PseudonymID,
		PseudonymHandle: c.PseudonymHandle,
		ActorRef:        c.ActorRef,
		TokenID:         c.ID,
	}
}

func mapVerifyError(err error) error {
	switch {
	case err == nil:
		return nil
	case IsExpired(err):
		return httpx.NewError(http.StatusUnauthorized, httpx.CodeTokenExpired, "Sesi telah berakhir. Silakan masuk kembali.")
	default:
		return httpx.Unauthenticated("Token tidak valid atau sudah kedaluwarsa.")
	}
}
