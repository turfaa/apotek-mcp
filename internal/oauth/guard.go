package oauth

import (
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// Limits on what an unauthenticated caller can make the OAuth endpoints do.
const (
	maxQueryBytes = 4 << 10
	maxStateBytes = 512
	// Per client IP, across /authorize and /token: a steady 1 a second,
	// bursts of 30. Signing in takes a handful of requests.
	ipRate  = rate.Limit(1)
	ipBurst = 30
)

// guard wraps the OAuth endpoints: no caching of anything they answer
// (codes travel in redirects), bounded query and state sizes, and a per-IP
// rate limit, since each /authorize stores a request and may fetch a client
// document.
func guard(next http.Handler) http.Handler {
	limiter := newIPLimiter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if len(r.URL.RawQuery) > maxQueryBytes || len(r.URL.Query().Get("state")) > maxStateBytes {
			http.Error(w, "request too large", http.StatusRequestURITooLong)
			return
		}
		if r.Method != http.MethodGet || r.URL.Path != "/.well-known/oauth-authorization-server" {
			if !limiter.allow(clientIP(r)) {
				w.Header().Set("Retry-After", "30")
				http.Error(w, "too many requests", http.StatusTooManyRequests)
				return
			}
		}
		withRequestedRedirect(next).ServeHTTP(w, r)
	})
}

// clientIP is the caller's address. The public port is reached only through
// the Cloudflare tunnel, which sets CF-Connecting-IP (overwriting any value
// the caller sent).
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type ipLimiter struct {
	mu       sync.Mutex
	limiters map[string]*rate.Limiter
	reset    time.Time
}

func newIPLimiter() *ipLimiter {
	return &ipLimiter{limiters: map[string]*rate.Limiter{}, reset: time.Now()}
}

func (l *ipLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Start over every 10 minutes, or when too many addresses are tracked,
	// so the map stays bounded.
	if time.Since(l.reset) > 10*time.Minute || len(l.limiters) > 10_000 {
		l.limiters = map[string]*rate.Limiter{}
		l.reset = time.Now()
	}
	lim, ok := l.limiters[ip]
	if !ok {
		lim = rate.NewLimiter(ipRate, ipBurst)
		l.limiters[ip] = lim
	}
	return lim.Allow()
}
