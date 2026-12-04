package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zerocool979/olion/pkg/authn"
	"github.com/zerocool979/olion/pkg/httpx"
)

// Limiter is a fixed-window in-memory limiter. It is intentionally simple:
// M1 runs one gateway instance and the contract only requires a bounded rate.
type Limiter struct {
	limit  int
	window time.Duration

	mu      sync.Mutex
	buckets map[string]*windowBucket
}

type windowBucket struct {
	count int
	reset time.Time
}

// NewLimiter creates a policy.
func NewLimiter(rl RateLimit) *Limiter {
	return &Limiter{limit: rl.Limit, window: rl.Window, buckets: make(map[string]*windowBucket)}
}

// Allow consumes one token and returns whether the request may proceed plus
// the wait until the current window resets.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 20000 {
		for k, b := range l.buckets {
			if now.After(b.reset) {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok || now.After(b.reset) {
		l.buckets[key] = &windowBucket{count: 1, reset: now.Add(l.window)}
		return true, 0
	}
	if b.count >= l.limit {
		return false, time.Until(b.reset)
	}
	b.count++
	return true, 0
}

// clientIP extracts the caller address, trusting X-Forwarded-For only when the
// deployment explicitly enables it.
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if ip := net.ParseIP(first); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (g *Gateway) rateLimit(l *Limiter, key func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, retry := l.Allow(key(r))
		if !ok {
			seconds := int(retry.Seconds()) + 1
			httpx.RetryAfterHeader(w, seconds)
			httpx.WriteError(w, r, httpx.RateLimited(retry))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (g *Gateway) ipKey(r *http.Request) string { return clientIP(r, g.cfg.TrustProxy) }

func (g *Gateway) userKey(r *http.Request) string {
	if id, ok := authn.IdentityFromRequest(r); ok && id.UserID != "" {
		return "user:" + id.UserID
	}
	return "ip:" + g.ipKey(r)
}

// discussionListLimit applies the search policy when q is present and the read
// policy otherwise.
func (g *Gateway) discussionListLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.URL.Query().Get("q")) != "" {
			g.rateLimit(g.searchLimiter, g.ipKey, next).ServeHTTP(w, r)
			return
		}
		g.rateLimit(g.readLimiter, g.ipKey, next).ServeHTTP(w, r)
	})
}
