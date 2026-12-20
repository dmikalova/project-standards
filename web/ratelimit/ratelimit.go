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
// Refusals are logged as one summary a minute, not one line a request: the
// "rate limit" warning holds the number of refused requests and IPs, and the
// IPs with the most refusals. The counts of a minute without a later request
// are logged with the next request.
//
// A client that keeps sending requests after the 429 gets a ban: BanAfter
// refusals within BanWindow block all its requests for the first length of
// BanFor. Each repeat offense takes the next, longer length. The limiter
// remembers the offenses for BanMemory after the end of the last ban. A ban
// is one "rate limit ban" warning. A banned request is counted in the
// summary too.
//
// The environment variable RATE_LIMIT_DISABLED=true turns the limit off
// without a deploy of new code.
package ratelimit

import (
	"cmp"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"slices"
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
	// BanAfter is the number of refusals within BanWindow that start a
	// ban. Zero turns the bans off.
	BanAfter int
	// BanWindow is the time in which BanAfter refusals start a ban.
	BanWindow time.Duration
	// BanFor holds the length of each ban in order. A repeat offense takes
	// the next length, and the last length repeats.
	BanFor []time.Duration
	// BanMemory is the time after the end of a ban in which a new ban is a
	// repeat offense.
	BanMemory time.Duration
}

// Default allows 20 requests a second with bursts of 100, and 2,000 requests
// an hour. A person who reads the site does not get near these limits. A
// crawler that sends 8 requests a second gets the 429 after about 4 minutes.
// A client with 100 refusals in 15 minutes gets a ban of 1 hour, then 6
// hours, 1 day and 1 week for each repeat within a week.
var Default = Config{
	PerSecond: 20,
	Burst:     100,
	PerHour:   2000,
	Exempt:    []string{"/static/", "/health", "/robots.txt"},
	BanAfter:  100,
	BanWindow: 15 * time.Minute,
	BanFor:    []time.Duration{time.Hour, 6 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour},
	BanMemory: 7 * 24 * time.Hour,
}

// idle is the time after which a client's buckets are full again, so the
// limiter can forget the client. The hourly bucket needs one hour.
const idle = time.Hour

// sweepEvery is the time between two sweeps of the idle clients.
const sweepEvery = time.Minute

// reportEvery is the shortest time between two refusal summaries.
const reportEvery = time.Minute

// reportTop is the number of IPs that a summary names.
const reportTop = 5

type client struct {
	short, hourly *rate.Limiter
	seen          time.Time
	// strikes counts the refusals since strikeStart.
	strikes     int
	strikeStart time.Time
	// offenses counts the bans. The client is banned before bannedUntil.
	offenses    int
	bannedUntil time.Time
}

type limiter struct {
	next    http.Handler
	cfg     Config
	now     func() time.Time
	mu      sync.Mutex
	clients map[string]*client
	swept   time.Time
	log     *slog.Logger
	// refused counts the refusals of each IP since the last summary.
	refused  map[string]*refusals
	reported time.Time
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
		log:     slog.Default(),
		refused: map[string]*refusals{},
	}
}

func (l *limiter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	for _, p := range l.cfg.Exempt {
		if strings.HasPrefix(r.URL.Path, p) {
			l.next.ServeHTTP(w, r)

			return
		}
	}

	wait, report, ban := l.take(ClientIP(r), r.UserAgent())
	if ban != nil {
		l.log.Warn("rate limit ban", ban...)
	}

	if report != nil {
		l.log.Warn("rate limit", report...)
	}

	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		http.Error(w, "Too many requests. Try again later.", http.StatusTooManyRequests)

		return
	}

	l.next.ServeHTTP(w, r)
}

// refusals are the refused requests of one IP since the last summary.
type refusals struct {
	IP        string `json:"ip"`
	Refused   int    `json:"refused"`
	UserAgent string `json:"user_agent"`
}

// take takes one token from both buckets of ip. If a bucket is empty, it
// takes none, counts the refusal, and returns the time until both have a
// token. report holds the log attributes of a refusal summary that is due,
// or nil. ban holds the log attributes of a new ban, or nil.
func (l *limiter) take(ip, agent string) (wait time.Duration, report, ban []any) {
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	defer func() { report = l.report(now) }()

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

	if now.Before(c.bannedUntil) {
		l.refuse(ip, agent)

		return c.bannedUntil.Sub(now), nil, nil
	}

	short := c.short.ReserveN(now, 1)
	hourly := c.hourly.ReserveN(now, 1)

	wait = max(short.DelayFrom(now), hourly.DelayFrom(now))
	if wait == 0 {
		return 0, nil, nil
	}

	short.CancelAt(now)
	hourly.CancelAt(now)
	l.refuse(ip, agent)

	if d := l.strike(c, now); d > 0 {
		return d, nil, []any{
			"ip", ip,
			"user_agent", agent,
			"offense", c.offenses,
			"for", d.String(),
		}
	}

	return wait, nil, nil
}

// refuse counts a refusal of ip for the summary.
func (l *limiter) refuse(ip, agent string) {
	f, ok := l.refused[ip]
	if !ok {
		f = &refusals{IP: ip, UserAgent: agent}
		l.refused[ip] = f
	}

	f.Refused++
}

// strike counts a refusal of c. It starts a ban and returns its length
// when c has BanAfter refusals within BanWindow, or returns zero.
func (l *limiter) strike(c *client, now time.Time) time.Duration {
	if l.cfg.BanAfter <= 0 || len(l.cfg.BanFor) == 0 {
		return 0
	}

	if now.Sub(c.strikeStart) > l.cfg.BanWindow {
		c.strikeStart, c.strikes = now, 0
	}

	c.strikes++
	if c.strikes < l.cfg.BanAfter {
		return 0
	}

	if now.Sub(c.bannedUntil) > l.cfg.BanMemory {
		c.offenses = 0
	}

	d := l.cfg.BanFor[min(c.offenses, len(l.cfg.BanFor)-1)]
	c.offenses++
	c.bannedUntil = now.Add(d)
	c.strikes = 0

	return d
}

// report returns the log attributes of the refusals since the last summary,
// and starts a new count. It returns nil if there are no refusals, or if the
// last summary is less than reportEvery old. The first refusal after a quiet
// minute is reported at once, so an alert on the log comes without delay.
func (l *limiter) report(now time.Time) []any {
	if len(l.refused) == 0 || now.Sub(l.reported) < reportEvery {
		return nil
	}

	all := make([]*refusals, 0, len(l.refused))
	total := 0

	for _, f := range l.refused {
		all = append(all, f)
		total += f.Refused
	}

	slices.SortFunc(all, func(a, b *refusals) int {
		return cmp.Or(cmp.Compare(b.Refused, a.Refused), cmp.Compare(a.IP, b.IP))
	})

	l.refused = map[string]*refusals{}
	l.reported = now

	return []any{
		"refused", total,
		"ips", len(all),
		"top", all[:min(len(all), reportTop)],
	}
}

// sweep forgets the clients that were idle long enough for full buckets.
func (l *limiter) sweep(now time.Time) {
	if now.Sub(l.swept) < sweepEvery {
		return
	}

	l.swept = now

	for ip, c := range l.clients {
		// Keep an offender until its offenses are forgotten, so a repeat
		// gets the longer ban.
		if c.offenses > 0 && now.Sub(c.bannedUntil) <= l.cfg.BanMemory {
			continue
		}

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
