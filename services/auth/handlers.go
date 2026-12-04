package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
)

// Handler exposes the Auth Service HTTP contract.
type Handler struct {
	cfg    Config
	svc    *Service
	logger *logx.Logger
}

// NewHandler creates the HTTP layer.
func NewHandler(cfg Config, svc *Service, logger *logx.Logger) *Handler {
	return &Handler{cfg: cfg, svc: svc, logger: logger}
}

// Router builds the service mux. Internal routes are never registered here.
func (h *Handler) Router(verifier *authn.Verifier) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/jwks.json", h.jwks)

	mux.HandleFunc("POST /api/v1/auth/register", h.register)
	mux.HandleFunc("POST /api/v1/auth/login", h.login)
	mux.HandleFunc("POST /api/v1/auth/refresh", h.refresh)
	mux.HandleFunc("POST /api/v1/auth/logout", h.logout)
	mux.HandleFunc("POST /api/v1/auth/verify-email/request", h.verifyRequest)
	mux.HandleFunc("POST /api/v1/auth/verify-email/confirm", h.verifyConfirm)
	mux.HandleFunc("POST /api/v1/auth/password/forgot", h.forgotPassword)
	mux.HandleFunc("POST /api/v1/auth/password/reset", h.resetPassword)
	mux.Handle("PATCH /api/v1/auth/password", authn.RequireAuth(verifier, http.HandlerFunc(h.changePassword)))

	mux.Handle("GET /api/v1/users/me", authn.RequireAuth(verifier, http.HandlerFunc(h.me)))
	mux.Handle("PATCH /api/v1/users/me/profile", authn.RequireAuth(verifier, http.HandlerFunc(h.updateProfile)))
	mux.Handle("GET /api/v1/users/me/pseudonyms", authn.RequireAuth(verifier, http.HandlerFunc(h.listPseudonyms)))
	mux.Handle("POST /api/v1/users/me/pseudonyms", authn.RequireAuth(verifier, http.HandlerFunc(h.changePseudonym)))

	mux.HandleFunc("GET /api/v1/pseudonyms/availability", h.availability)
	mux.HandleFunc("GET /api/v1/pseudonyms/{handle}", h.publicProfile)
	return mux
}

// DTOs ---------------------------------------------------------------------

type userDTO struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	Role          string `json:"role"`
	EmailVerified bool   `json:"email_verified"`
}

type pseudonymDTO struct {
	ID        string  `json:"id"`
	Handle    string  `json:"handle"`
	Bio       *string `json:"bio"`
	AvatarURL *string `json:"avatar_url"`
	CreatedAt string  `json:"created_at"`
}

type pseudonymListDTO struct {
	ID        string  `json:"id"`
	Handle    string  `json:"handle"`
	Bio       *string `json:"bio"`
	AvatarURL *string `json:"avatar_url"`
	IsActive  bool    `json:"is_active"`
	CreatedAt string  `json:"created_at"`
	RetiredAt *string `json:"retired_at"`
}

type pseudonymProfileDTO struct {
	ID        string  `json:"id"`
	Handle    string  `json:"handle"`
	Bio       *string `json:"bio"`
	AvatarURL *string `json:"avatar_url"`
	Role      string  `json:"role"`
	JoinedAt  string  `json:"joined_at"`
}

type loginDTO struct {
	AccessToken string       `json:"access_token"`
	TokenType   string       `json:"token_type"`
	ExpiresIn   int          `json:"expires_in"`
	User        userDTO      `json:"user"`
	Pseudonym   pseudonymDTO `json:"pseudonym"`
}

func toUser(u *User) userDTO {
	return userDTO{ID: u.ID, Email: u.Email, Role: u.Role, EmailVerified: u.EmailVerifiedAt != nil}
}

func toPseudonym(p *Pseudonym) pseudonymDTO {
	return pseudonymDTO{ID: p.ID, Handle: p.Handle, Bio: p.Bio, AvatarURL: p.AvatarURL, CreatedAt: httpx.FormatTime(p.CreatedAt)}
}

func toLogin(l *LoginResult) loginDTO {
	return loginDTO{
		AccessToken: l.AccessToken,
		TokenType:   "Bearer",
		ExpiresIn:   l.ExpiresIn,
		User:        toUser(l.User),
		Pseudonym:   toPseudonym(l.Pseudonym),
	}
}

// Requests -----------------------------------------------------------------

type credentialsRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type emailRequest struct {
	Email string `json:"email"`
}

type tokenRequest struct {
	Token string `json:"token"`
}

type resetRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type optionalString struct {
	Set   bool
	Value *string
}

func (o *optionalString) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	o.Value = &s
	return nil
}

type profileRequest struct {
	Bio       optionalString `json:"bio"`
	AvatarURL optionalString `json:"avatar_url"`
}

type handleRequest struct {
	Handle string `json:"handle"`
}

// Handlers -----------------------------------------------------------------

func (h *Handler) jwks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(h.svc.signer.JWKS())
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	user, pseudonym, appErr := h.svc.Register(r.Context(), req.Email, req.Password, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusCreated, map[string]any{
		"user":      toUser(user),
		"pseudonym": toPseudonym(pseudonym),
	})
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	result, appErr := h.svc.Login(r.Context(), req.Email, req.Password, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	h.setRefreshCookie(w, result.RefreshToken)
	httpx.WriteData(w, r, http.StatusOK, toLogin(result))
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(h.cfg.CookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		h.clearRefreshCookie(w)
		httpx.WriteError(w, r, httpx.Unauthenticated("Sesi tidak ditemukan. Silakan masuk kembali."))
		return
	}
	result, appErr := h.svc.Refresh(r.Context(), cookie.Value)
	if appErr != nil {
		h.clearRefreshCookie(w)
		httpx.WriteError(w, r, appErr)
		return
	}
	h.setRefreshCookie(w, result.RefreshToken)
	httpx.WriteData(w, r, http.StatusOK, toLogin(result))
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(h.cfg.CookieName); err == nil {
		h.svc.Logout(r.Context(), cookie.Value)
	}
	h.clearRefreshCookie(w)
	httpx.WriteNoContent(w, r)
}

func (h *Handler) verifyRequest(w http.ResponseWriter, r *http.Request) {
	var req emailRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	h.svc.RequestEmailVerification(r.Context(), req.Email)
	httpx.WriteData(w, r, http.StatusAccepted, map[string]any{"accepted": true})
}

func (h *Handler) verifyConfirm(w http.ResponseWriter, r *http.Request) {
	var req tokenRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if appErr := h.svc.ConfirmEmail(r.Context(), req.Token); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, map[string]any{"email_verified": true})
}

func (h *Handler) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var req emailRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	h.svc.ForgotPassword(r.Context(), req.Email)
	httpx.WriteData(w, r, http.StatusAccepted, map[string]any{"accepted": true})
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	var req resetRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if appErr := h.svc.ResetPassword(r.Context(), req.Token, req.NewPassword); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteNoContent(w, r)
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	var req changePasswordRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	if appErr := h.svc.ChangePassword(r.Context(), id.UserID, req.CurrentPassword, req.NewPassword); appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	h.clearRefreshCookie(w)
	httpx.WriteNoContent(w, r)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	user, pseudonym, appErr := h.svc.Me(r.Context(), id.UserID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, map[string]any{
		"user":      toUser(user),
		"pseudonym": toPseudonym(pseudonym),
	})
}

func (h *Handler) updateProfile(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	var req profileRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	p, appErr := h.svc.UpdateProfile(r.Context(), id.UserID, req.Bio.Set, req.Bio.Value, req.AvatarURL.Set, req.AvatarURL.Value)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, toPseudonym(p))
}

func (h *Handler) listPseudonyms(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	list, appErr := h.svc.ListPseudonyms(r.Context(), id.UserID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	out := make([]pseudonymListDTO, 0, len(list))
	for _, p := range list {
		item := pseudonymListDTO{
			ID: p.ID, Handle: p.Handle, Bio: p.Bio, AvatarURL: p.AvatarURL,
			IsActive: p.IsActive, CreatedAt: httpx.FormatTime(p.CreatedAt),
		}
		if p.RetiredAt != nil {
			s := httpx.FormatTime(*p.RetiredAt)
			item.RetiredAt = &s
		}
		out = append(out, item)
	}
	httpx.WriteData(w, r, http.StatusOK, out)
}

func (h *Handler) changePseudonym(w http.ResponseWriter, r *http.Request) {
	id, _ := authn.IdentityFromRequest(r)
	var req handleRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.WriteError(w, r, err)
		return
	}
	p, appErr := h.svc.ChangePseudonym(r.Context(), id.UserID, req.Handle, httpx.FromRequest(r).TraceID)
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteJSON(w, r, http.StatusCreated, toPseudonym(p), &httpx.Meta{RefreshRequired: boolPtr(true)})
}

func (h *Handler) availability(w http.ResponseWriter, r *http.Request) {
	handle, available, appErr := h.svc.Availability(r.Context(), r.URL.Query().Get("handle"))
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, map[string]any{"handle": handle, "available": available})
}

func (h *Handler) publicProfile(w http.ResponseWriter, r *http.Request) {
	p, appErr := h.svc.PublicProfile(r.Context(), r.PathValue("handle"))
	if appErr != nil {
		httpx.WriteError(w, r, appErr)
		return
	}
	httpx.WriteData(w, r, http.StatusOK, pseudonymProfileDTO{
		ID: p.ID, Handle: p.Handle, Bio: p.Bio, AvatarURL: p.AvatarURL,
		Role: p.Role, JoinedAt: httpx.FormatTime(p.JoinedAt),
	})
}

// Cookies ------------------------------------------------------------------

func (h *Handler) setRefreshCookie(w http.ResponseWriter, raw string) {
	http.SetCookie(w, &http.Cookie{
		Name:     h.cfg.CookieName,
		Value:    raw,
		Path:     h.cfg.CookiePath,
		Domain:   h.cfg.CookieDomain,
		MaxAge:   int(h.cfg.RefreshTTL.Seconds()),
		Expires:  time.Now().UTC().Add(h.cfg.RefreshTTL),
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     h.cfg.CookieName,
		Value:    "",
		Path:     h.cfg.CookiePath,
		Domain:   h.cfg.CookieDomain,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0).UTC(),
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func boolPtr(v bool) *bool { return &v }
