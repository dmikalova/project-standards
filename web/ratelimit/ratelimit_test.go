package ratelimit

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// clock is a fake time that the tests move by hand.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTest(cfg Config) (*limiter, *clock) {
	c := &clock{t: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	ok := http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
	)

	return newLimiter(ok, cfg, c.now), c
}

func send(h http.Handler, path, xff string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func TestBurstThenRefill(t *testing.T) {
	l, c := newTest(Config{PerSecond: 2, Burst: 3, PerHour: 1000})

	for i := range 3 {
		if w := send(l, "/", "1.1.1.1"); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}

	w := send(l, "/", "1.1.1.1")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("over the burst: %d Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}

	// Another client has its own buckets.
	if w := send(l, "/", "2.2.2.2"); w.Code != http.StatusOK {
		t.Errorf("other client: %d", w.Code)
	}

	c.t = c.t.Add(500 * time.Millisecond)

	if w := send(l, "/", "1.1.1.1"); w.Code != http.StatusOK {
		t.Errorf("after the refill: %d", w.Code)
	}
}

func TestHourlyLimit(t *testing.T) {
	l, c := newTest(Config{PerSecond: 1000, Burst: 1000, PerHour: 10})

	for range 10 {
		send(l, "/", "1.1.1.1")
	}

	w := send(l, "/", "1.1.1.1")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "360" {
		t.Fatalf("over the hour: %d Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}

	// A refused request takes no token, so the wait does not grow.
	for range 5 {
		send(l, "/", "1.1.1.1")
	}

	c.t = c.t.Add(6 * time.Minute)

	if w := send(l, "/", "1.1.1.1"); w.Code != http.StatusOK {
		t.Errorf("after 6 minutes: %d", w.Code)
	}
}

func TestExempt(t *testing.T) {
	l, _ := newTest(Config{PerSecond: 1, Burst: 1, PerHour: 1, Exempt: []string{"/static/"}})

	send(l, "/", "1.1.1.1")

	if w := send(l, "/static/app.css", "1.1.1.1"); w.Code != http.StatusOK {
		t.Errorf("exempt path: %d", w.Code)
	}

	if w := send(l, "/", "1.1.1.1"); w.Code != http.StatusTooManyRequests {
		t.Errorf("limited path: %d", w.Code)
	}
}

func TestSweepForgetsIdleClients(t *testing.T) {
	l, c := newTest(Default)

	send(l, "/", "1.1.1.1")
	c.t = c.t.Add(30 * time.Minute)
	send(l, "/", "2.2.2.2")

	c.t = c.t.Add(31 * time.Minute)
	send(l, "/", "3.3.3.3")

	if _, ok := l.clients["1.1.1.1"]; ok {
		t.Error("the idle client is still kept")
	}

	if _, ok := l.clients["2.2.2.2"]; !ok {
		t.Error("the recent client was forgotten")
	}
}

func TestClientIP(t *testing.T) {
	for _, c := range []struct{ xff, remote, want string }{
		{"203.0.113.9", "10.0.0.1:1234", "203.0.113.9"},
		{"6.6.6.6, 203.0.113.9", "10.0.0.1:1234", "203.0.113.9"},
		{"", "10.0.0.1:1234", "10.0.0.1"},
		{"", "pipe", "pipe"},
		{" , ", "10.0.0.1:1234", "10.0.0.1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = c.remote

		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}

		if got := ClientIP(r); got != c.want {
			t.Errorf("ClientIP(%q, %q) = %q, want %q", c.xff, c.remote, got, c.want)
		}
	}
}

func TestWrapDisabled(t *testing.T) {
	next := http.NotFoundHandler()

	t.Setenv(DisableEnv, "true")

	if h := Wrap(next, Default); h == nil {
		t.Fatal("nil handler")
	} else if _, ok := h.(*limiter); ok {
		t.Error("the limit is on with RATE_LIMIT_DISABLED=true")
	}

	t.Setenv(DisableEnv, "")

	if _, ok := Wrap(next, Default).(*limiter); !ok {
		t.Error("the limit is off by default")
	}
}

// TestRefusalSummary checks that refusals are logged as one summary a minute,
// with the IPs that have the most refusals first.
func TestRefusalSummary(t *testing.T) {
	l, c := newTest(Config{PerSecond: 1, Burst: 1, PerHour: 1000})

	var buf bytes.Buffer

	l.log = slog.New(slog.NewJSONHandler(&buf, nil))

	type summary struct {
		Msg     string     `json:"msg"`
		Refused int        `json:"refused"`
		IPs     int        `json:"ips"`
		Top     []refusals `json:"top"`
	}

	read := func() []summary {
		var out []summary

		for line := range bytes.Lines(buf.Bytes()) {
			var s summary
			if err := json.Unmarshal(line, &s); err != nil {
				t.Fatal(err)
			}

			out = append(out, s)
		}

		buf.Reset()

		return out
	}

	// The first refusal is logged at once.
	send(l, "/", "1.1.1.1")
	send(l, "/", "1.1.1.1")

	if got := read(); len(got) != 1 || got[0].Msg != "rate limit" || got[0].Refused != 1 {
		t.Fatalf("first refusal: %+v", got)
	}

	// The next refusals in the minute are only counted.
	for range 3 {
		send(l, "/", "1.1.1.1")
	}

	for i := range 7 {
		send(l, "/", "2.2.2."+string(rune('0'+i)))
		send(l, "/", "2.2.2."+string(rune('0'+i)))
	}

	if got := read(); len(got) != 0 {
		t.Fatalf("logged inside the minute: %+v", got)
	}

	// An allowed request after the minute logs the summary.
	c.t = c.t.Add(reportEvery)
	send(l, "/", "3.3.3.3")

	got := read()
	if len(got) != 1 {
		t.Fatalf("summaries after the minute: %+v", got)
	}

	s := got[0]
	if s.Refused != 10 || s.IPs != 8 || len(s.Top) != reportTop ||
		s.Top[0].IP != "1.1.1.1" || s.Top[0].Refused != 3 || s.Top[1].IP != "2.2.2.0" {
		t.Errorf("summary: %+v", s)
	}

	// Nothing more is logged without new refusals.
	c.t = c.t.Add(reportEvery)
	send(l, "/", "3.3.3.3")

	if got := read(); len(got) != 0 {
		t.Errorf("logged with no refusals: %+v", got)
	}
}

// banTest is a config with a ban after 3 refusals, then a longer one.
var banTest = Config{
	PerSecond: 1, Burst: 1, PerHour: 1000,
	BanAfter: 3, BanWindow: time.Minute,
	BanFor:    []time.Duration{time.Hour, 6 * time.Hour},
	BanMemory: 24 * time.Hour,
}

// refuseUntilBan sends one allowed request and then the refusals that start
// a ban, and returns the Retry-After of the last answer.
func refuseUntilBan(t *testing.T, l *limiter, ip string) string {
	t.Helper()

	if w := send(l, "/", ip); w.Code != http.StatusOK {
		t.Fatalf("first request: %d", w.Code)
	}

	var w *httptest.ResponseRecorder
	for range banTest.BanAfter {
		w = send(l, "/", ip)
	}

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("refusal: %d", w.Code)
	}

	return w.Header().Get("Retry-After")
}

// TestBanEscalates checks that a client that keeps sending after the 429
// gets a ban, that a repeat gets the next length, and that the offenses are
// forgotten after BanMemory.
func TestBanEscalates(t *testing.T) {
	l, c := newTest(banTest)

	var buf bytes.Buffer

	l.log = slog.New(slog.NewJSONHandler(&buf, nil))

	if got := refuseUntilBan(t, l, "1.1.1.1"); got != "3600" {
		t.Fatalf("first ban: Retry-After %q", got)
	}

	if !bytes.Contains(buf.Bytes(), []byte(`"msg":"rate limit ban"`)) ||
		!bytes.Contains(buf.Bytes(), []byte(`"offense":1`)) {
		t.Errorf("no ban log line: %s", buf.String())
	}

	// The ban holds, though the buckets are full again.
	c.t = c.t.Add(30 * time.Minute)

	if w := send(l, "/", "1.1.1.1"); w.Code != http.StatusTooManyRequests ||
		w.Header().Get("Retry-After") != "1800" {
		t.Errorf("during the ban: %d Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}

	// Another client is not banned.
	if w := send(l, "/", "2.2.2.2"); w.Code != http.StatusOK {
		t.Errorf("other client: %d", w.Code)
	}

	c.t = c.t.Add(31 * time.Minute)

	if got := refuseUntilBan(t, l, "1.1.1.1"); got != "21600" {
		t.Errorf("repeat ban: Retry-After %q", got)
	}

	// The idle sweep keeps the offender while it remembers the offense.
	c.t = c.t.Add(6*time.Hour + 2*time.Hour)
	send(l, "/", "3.3.3.3")

	if _, ok := l.clients["1.1.1.1"]; !ok {
		t.Fatal("the sweep forgot the offender")
	}

	c.t = c.t.Add(24 * time.Hour)

	if got := refuseUntilBan(t, l, "1.1.1.1"); got != "3600" {
		t.Errorf("after the memory: Retry-After %q", got)
	}
}

// TestNoBanWithoutConfig checks that a config without BanAfter never bans.
func TestNoBanWithoutConfig(t *testing.T) {
	l, c := newTest(Config{PerSecond: 1, Burst: 1, PerHour: 1000})

	for range 50 {
		send(l, "/", "1.1.1.1")
	}

	c.t = c.t.Add(time.Second)

	if w := send(l, "/", "1.1.1.1"); w.Code != http.StatusOK {
		t.Errorf("after the refill: %d", w.Code)
	}
}
