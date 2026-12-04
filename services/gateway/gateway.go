package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
	"github.com/zerocool979/olion/pkg/logx"
	"github.com/zerocool979/olion/pkg/server"
)

type authMode int

const (
	authPublic authMode = iota
	authOptional
	authUser
	authModerator
	authAdmin
)

type limitMode int

const (
	limitNone limitMode = iota
	limitAuth
	limitEmail
	limitWrite
	limitSearch
	limitRead
)

// Gateway is the single public entry point. It owns CORS, request/trace
// identifiers, early JWT/RBAC checks, rate limiting and reverse proxying.
// Domain services still verify every token themselves (decision D-05).
type Gateway struct {
	cfg      Config
	logger   *logx.Logger
	verifier *authn.Verifier

	proxies map[string]*httputil.ReverseProxy

	authLimiter   *Limiter
	emailLimiter  *Limiter
	writeLimiter  *Limiter
	searchLimiter *Limiter
	readLimiter   *Limiter
}

// NewGateway validates upstream configuration and builds the public handler.
func NewGateway(cfg Config, logger *logx.Logger, verifier *authn.Verifier) (*Gateway, error) {
	if logger == nil {
		logger = logx.New(logx.Config{Service: "gateway", Output: nil})
	}
	if verifier == nil {
		return nil, errors.New("gateway: verifier wajib ada")
	}
	g := &Gateway{
		cfg:           cfg,
		logger:        logger,
		verifier:      verifier,
		proxies:       make(map[string]*httputil.ReverseProxy),
		authLimiter:   NewLimiter(cfg.AuthRate),
		emailLimiter:  NewLimiter(cfg.EmailRate),
		writeLimiter:  NewLimiter(cfg.WriteRate),
		searchLimiter: NewLimiter(cfg.SearchRate),
		readLimiter:   NewLimiter(cfg.ReadRate),
	}

	targets := map[string]string{
		"auth":       cfg.AuthURL,
		"discussion": cfg.DiscussionURL,
		"moderation": cfg.ModerationURL,
	}
	for name, raw := range targets {
		if strings.TrimSpace(raw) == "" {
			return nil, fmt.Errorf("gateway: URL %s wajib diisi", name)
		}
	}
	if strings.TrimSpace(cfg.AnalyticsURL) != "" {
		targets["analytics"] = cfg.AnalyticsURL
	}
	for name, raw := range targets {
		target, err := url.Parse(raw)
		if err != nil || target.Scheme == "" || target.Host == "" {
			return nil, fmt.Errorf("gateway: URL %s tidak valid", name)
		}
		if target.Scheme != "http" && target.Scheme != "https" {
			return nil, fmt.Errorf("gateway: skema URL %s harus http atau https", name)
		}
		g.proxies[name] = newProxy(name, target, cfg, logger)
	}
	return g, nil
}

// Handler returns the fully wrapped public HTTP handler.
func (g *Gateway) Handler() http.Handler {
	return server.Chain(g.routes(),
		httpx.EnsureContext,
		httpx.Recovery,
		g.logging,
		g.rejectInternal,
		g.cors,
		httpx.MaxBodyMiddleware,
	)
}

func (g *Gateway) routes() http.Handler {
	mux := http.NewServeMux()
	add := func(pattern, upstream string, auth authMode, limit limitMode) {
		mux.Handle(pattern, g.wrap(g.proxyFor(upstream), auth, limit))
	}

	// Auth Service ---------------------------------------------------------
	add("GET /.well-known/jwks.json", "auth", authPublic, limitRead)
	add("POST /api/v1/auth/register", "auth", authPublic, limitAuth)
	add("POST /api/v1/auth/login", "auth", authPublic, limitAuth)
	add("POST /api/v1/auth/refresh", "auth", authPublic, limitAuth)
	add("POST /api/v1/auth/logout", "auth", authUser, limitWrite)
	add("POST /api/v1/auth/verify-email/request", "auth", authPublic, limitEmail)
	add("POST /api/v1/auth/verify-email/confirm", "auth", authPublic, limitAuth)
	add("POST /api/v1/auth/password/forgot", "auth", authPublic, limitEmail)
	add("POST /api/v1/auth/password/reset", "auth", authPublic, limitAuth)
	add("PATCH /api/v1/auth/password", "auth", authUser, limitWrite)
	add("GET /api/v1/users/me", "auth", authUser, limitRead)
	add("PATCH /api/v1/users/me/profile", "auth", authUser, limitWrite)
	add("GET /api/v1/users/me/pseudonyms", "auth", authUser, limitRead)
	add("POST /api/v1/users/me/pseudonyms", "auth", authUser, limitWrite)
	add("GET /api/v1/pseudonyms/availability", "auth", authPublic, limitRead)
	add("GET /api/v1/pseudonyms/{handle}", "auth", authPublic, limitRead)

	// Discussion Service ---------------------------------------------------
	add("GET /api/v1/categories", "discussion", authPublic, limitRead)
	add("GET /api/v1/discussions", "discussion", authOptional, limitSearch)
	add("POST /api/v1/discussions", "discussion", authUser, limitWrite)
	add("GET /api/v1/discussions/{id}", "discussion", authOptional, limitRead)
	add("PATCH /api/v1/discussions/{id}", "discussion", authUser, limitWrite)
	add("DELETE /api/v1/discussions/{id}", "discussion", authUser, limitWrite)
	add("GET /api/v1/discussions/{id}/comments", "discussion", authOptional, limitRead)
	add("POST /api/v1/discussions/{id}/comments", "discussion", authUser, limitWrite)
	add("GET /api/v1/comments", "discussion", authOptional, limitRead)
	add("PATCH /api/v1/comments/{id}", "discussion", authUser, limitWrite)
	add("DELETE /api/v1/comments/{id}", "discussion", authUser, limitWrite)
	add("PUT /api/v1/discussions/{id}/vote", "discussion", authUser, limitWrite)
	add("PUT /api/v1/comments/{id}/vote", "discussion", authUser, limitWrite)

	// Moderation Service ---------------------------------------------------
	add("POST /api/v1/reports", "moderation", authUser, limitWrite)
	add("GET /api/v1/moderation/reports", "moderation", authModerator, limitRead)
	add("GET /api/v1/moderation/reports/{id}", "moderation", authModerator, limitRead)
	add("POST /api/v1/moderation/actions", "moderation", authModerator, limitWrite)
	add("POST /api/v1/moderation/reports/{id}/resolve", "moderation", authModerator, limitWrite)
	add("GET /api/v1/moderation/actions", "moderation", authModerator, limitRead)

	// Analytics API (Person 2 owns the service and its data) ----------------
	add("GET /api/v1/analytics/overview", "analytics", authModerator, limitRead)
	add("GET /api/v1/analytics/activity/daily", "analytics", authModerator, limitRead)
	add("GET /api/v1/analytics/moderation/daily", "analytics", authModerator, limitRead)
	add("GET /api/v1/analytics/pipeline/errors", "analytics", authAdmin, limitRead)
	add("GET /api/v1/analytics/logs", "analytics", authAdmin, limitRead)
	add("/api/v1/analytics/", "analytics", authModerator, limitRead)

	// Anything else, including a wrong method on a known path, gets the
	// contract envelope instead of net/http's plain-text 404/405.
	mux.HandleFunc("/", g.notFound)
	return mux
}

func (g *Gateway) wrap(proxy http.Handler, auth authMode, limit limitMode) http.Handler {
	h := proxy
	switch limit {
	case limitAuth:
		h = g.rateLimit(g.authLimiter, g.ipKey, h)
	case limitEmail:
		h = g.rateLimit(g.emailLimiter, g.ipKey, h)
	case limitWrite:
		h = g.rateLimit(g.writeLimiter, g.userKey, h)
	case limitSearch:
		h = g.discussionListLimit(h)
	case limitRead:
		h = g.rateLimit(g.readLimiter, g.ipKey, h)
	}

	switch auth {
	case authOptional:
		h = authn.OptionalAuth(g.verifier, h)
	case authUser:
		h = authn.RequireAuth(g.verifier, h)
	case authModerator:
		h = authn.RequireAuth(g.verifier, authn.RequireRole(authn.RoleModerator, h))
	case authAdmin:
		h = authn.RequireAuth(g.verifier, authn.RequireRole(authn.RoleAdmin, h))
	}
	return httpx.Timeout(g.cfg.ProxyTimeout)(h)
}

func (g *Gateway) proxyFor(name string) http.Handler {
	if p, ok := g.proxies[name]; ok && p != nil {
		return p
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteError(w, r, httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, "Layanan terkait belum tersedia."))
	})
}

func (g *Gateway) notFound(w http.ResponseWriter, r *http.Request) {
	httpx.WriteError(w, r, httpx.NotFound("Endpoint tidak ditemukan."))
}

func (g *Gateway) logging(next http.Handler) http.Handler {
	return logx.Middleware(g.logger, next)
}

// rejectInternal guarantees that /internal/* never reaches a proxy, even
// before CORS or body handling runs.
func (g *Gateway) rejectInternal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + r.URL.Path)
		if p == "/internal" || strings.HasPrefix(p, "/internal/") {
			g.notFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *Gateway) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/v1/auth/") {
			w.Header().Set("Cache-Control", "no-store")
		}

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			if !g.originAllowed(origin) {
				httpx.WriteError(w, r, httpx.Forbidden("Origin tidak diizinkan."))
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			if r.Method == http.MethodOptions {
				w.Header().Add("Vary", "Access-Control-Request-Method")
				w.Header().Add("Vary", "Access-Control-Request-Headers")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				requested := strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers"))
				if requested == "" {
					requested = "Authorization, Content-Type, X-Request-Id, Traceparent"
				}
				w.Header().Set("Access-Control-Allow-Headers", requested)
				w.Header().Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *Gateway) originAllowed(origin string) bool {
	origin = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(origin)), "/")
	for _, allowed := range g.cfg.AllowedOrigins {
		allowed = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(allowed)), "/")
		if allowed == "*" || allowed == origin {
			return true
		}
	}
	return false
}

func newProxy(name string, target *url.URL, cfg Config, logger *logx.Logger) *httputil.ReverseProxy {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: cfg.ProxyTimeout,
	}

	return &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			if !cfg.TrustProxy {
				pr.Out.Header.Del("Forwarded")
				pr.Out.Header.Del("X-Forwarded-For")
				pr.Out.Header.Del("X-Forwarded-Host")
				pr.Out.Header.Del("X-Forwarded-Proto")
			}
			// Internal authentication is never accepted from, or exposed to,
			// public clients.
			pr.Out.Header.Del("X-Internal-Key")
			pr.Out.Header.Del("X-Real-Ip")
			pr.SetXForwarded()

			c := httpx.FromRequest(pr.In)
			if c.RequestID != "" {
				pr.Out.Header.Set(httpx.HeaderRequestID, c.RequestID)
			}
			if c.TraceID != "" {
				pr.Out.Header.Set(httpx.HeaderTraceID, c.TraceID)
			}
			if c.Traceparent != "" {
				pr.Out.Header.Set(httpx.HeaderTraceparent, c.Traceparent)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			c := httpx.FromContext(resp.Request.Context())
			if c.RequestID != "" {
				resp.Header.Set(httpx.HeaderRequestID, c.RequestID)
			}
			if c.TraceID != "" {
				resp.Header.Set(httpx.HeaderTraceID, c.TraceID)
			}
			// CORS is owned by the gateway; do not let an upstream duplicate
			// or weaken the policy.
			resp.Header.Del("Access-Control-Allow-Origin")
			resp.Header.Del("Access-Control-Allow-Credentials")
			resp.Header.Del("Access-Control-Allow-Methods")
			resp.Header.Del("Access-Control-Allow-Headers")
			resp.Header.Del("Access-Control-Max-Age")
			resp.Header.Set("X-Content-Type-Options", "nosniff")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if !errors.Is(err, context.Canceled) {
				logger.Error(r.Context(), "upstream request failed", err, map[string]any{"upstream": name})
			}
			httpx.WriteError(w, r, httpx.Upstream(err))
		},
	}
}
