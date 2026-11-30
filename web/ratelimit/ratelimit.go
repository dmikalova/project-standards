// Package ratelimit limits the requests of each client IP (ADR 0010).
//
// A Cloud Run service wraps its routes once:
//
//	return ratelimit.Wrap(securityHeaders(mux), ratelimit.Default)
//
// Each client IP gets two token buckets: a short bucket for bursts, such as a
// search that updates on each key, and an hourly bucket for crawlers that
// send requests without a pause. A request that either bucket refuses gets
// 429 Too Many Requests with a Retry-After header.
//
// The buckets live in the memory of one instance. With N instances a client
// can get up to N times the limit. The limits are generous, so that is fine.
//
// The environment variable RATE_LIMIT_DISABLED=true turns the limit off
// without a deploy of new code.
package ratelimit

import (
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// DisableEnv is the environment variable that turns the limit off.
const DisableEnv = "RATE_LIMIT_DISABLED"

// Config holds the limits of each client IP.
type Config struct {
	// PerSecond is the rate of the short bucket.
	PerSecond float64
	// Burst is the size of the short bucket.
	Burst int
	// PerHour is the size of the hourly bucket. It refills at PerHour per
	// hour.
	PerHour int
	// Exempt holds the path prefixes that the limit skips.
	Exempt []string
}

// Default allows 20 requests a second with bursts of 100, and 2,000 requests
// an hour. A person who reads the site does not get near these limits. A
// crawler that sends 8 requests a second gets the 429 after about 4 minutes.
var Default = Config{
	PerSecond: 20,
	Burst:     100,
	PerHour:   2000,
	Exempt:    []string{"/static/", "/health", "/robots.txt"},
}

// idle is the time after which a client's buckets are full again, so the
// limiter can forget the client. The hourly bucket needs one hour.
const idle = time.Hour

// sweepEvery is the time between two sweeps of the idle clients.
const sweepEvery = time.Minute

type client struct {
	short, hourly *rate.Limiter
	seen          time.Time
	limited       bool
}

type limiter struct {
	next    http.Handler
	cfg     Config
	now     func() time.Time
	mu      sync.Mutex
	clients map[string]*client
	swept   time.Time
}

// Wrap returns next behind the limit of cfg. If RATE_LIMIT_DISABLED is true,
// it returns next.
func Wrap(next http.Handler, cfg Config) http.Handler {
	if off, _ := strconv.ParseBool(os.Getenv(DisableEnv)); off {
		return next
	}

	return newLimiter(next, cfg, time.Now)
}

func newLimiter(next http.Handler, cfg Config, now func() time.Time) *limiter {
	return &limiter{
		next:    next,
		cfg:     cfg,
		now:     now,
		clients: map[string]*client{},
		swept:   now(),
	}
}

func (l *limiter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for _, p := range l.cfg.Exempt {
		if strings.HasPrefix(r.URL.Path, p) {
			l.next.ServeHTTP(w, r)

			return
		}
	}

	ip := ClientIP(r)

	wait, first := l.take(ip)
	if wait > 0 {
		if first {
			slog.Warn("rate limit", "ip", ip, "path", r.URL.Path, "user_agent", r.UserAgent())
		}

		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		http.Error(w, "Too many requests. Try again later.", http.StatusTooManyRequests)

		return
	}

	l.next.ServeHTTP(w, r)
}

// take takes one token from both buckets of ip. If a bucket is empty, it
// takes none and returns the time until both have a token. first is true for
// the first refusal after an allowed request.
func (l *limiter) take(ip string) (wait time.Duration, first bool) {
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	l.sweep(now)

	c, ok := l.clients[ip]
	if !ok {
		c = &client{
			short: rate.NewLimiter(rate.Limit(l.cfg.PerSecond), l.cfg.Burst),
			hourly: rate.NewLimiter(
				rate.Limit(float64(l.cfg.PerHour)/time.Hour.Seconds()),
				l.cfg.PerHour,
			),
		}
		l.clients[ip] = c
	}

	c.seen = now

	short := c.short.ReserveN(now, 1)
	hourly := c.hourly.ReserveN(now, 1)

	wait = max(short.DelayFrom(now), hourly.DelayFrom(now))
	if wait == 0 {
		c.limited = false

		return 0, false
	}

	short.CancelAt(now)
	hourly.CancelAt(now)

	first = !c.limited
	c.limited = true

	return wait, first
}

// sweep forgets the clients that were idle long enough for full buckets.
func (l *limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < sweepEvery {
		return
	}

	l.swept = now

	for ip, c := range l.clients {
		if now.Sub(c.seen) >= idle {
			delete(l.clients, ip)
		}
	}
}

// ClientIP returns the IP of the client. Cloud Run appends the client IP to
// X-Forwarded-For, so the last entry is the one that a client cannot forge.
// Without the header, it returns the host of the remote address.
func ClientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
			return ip
		}
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}
