package pagespeed

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sample is a trimmed API response: two categories with failing audits, one
// category with no score, a zero-weight audit and a passing audit.
const sample = `{
  "lighthouseResult": {
    "finalDisplayedUrl": "https://learn.keyforge.cards/",
    "lighthouseVersion": "12.8.2",
    "categories": {
      "performance": {"title": "Performance", "score": 0.874,
        "auditRefs": [{"id": "lcp", "weight": 25}, {"id": "cls", "weight": 25}, {"id": "info", "weight": 0}]},
      "accessibility": {"title": "Accessibility", "score": 1,
        "auditRefs": [{"id": "contrast", "weight": 7}]},
      "best-practices": {"title": "Best Practices", "score": null, "auditRefs": []},
      "seo": {"title": "SEO", "score": 0.9,
        "auditRefs": [{"id": "canonical", "weight": 1}, {"id": "manual", "weight": 1}, {"id": "missing", "weight": 1}]}
    },
    "audits": {
      "lcp": {"title": "Largest Contentful Paint", "score": 0.6, "displayValue": "3.1 s"},
      "cls": {"title": "Cumulative Layout Shift", "score": 0.2},
      "info": {"title": "Info", "score": 0},
      "contrast": {"title": "Contrast", "score": 1},
      "canonical": {"title": "Document has a valid rel=canonical", "score": 0},
      "manual": {"title": "Manual check", "score": null}
    }
  }
}`

func TestParse(t *testing.T) {
	r, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if r.URL != "https://learn.keyforge.cards/" || r.LighthouseVersion != "12.8.2" {
		t.Errorf("URL, version = %q, %q", r.URL, r.LighthouseVersion)
	}
	want := []Score{
		{ID: "performance", Title: "Performance", Score: 87},
		{ID: "accessibility", Title: "Accessibility", Score: 100},
		{ID: "seo", Title: "SEO", Score: 90},
	}
	if len(r.Scores) != len(want) {
		t.Fatalf("Scores = %+v", r.Scores)
	}
	for i, s := range want {
		if r.Scores[i] != s {
			t.Errorf("Scores[%d] = %+v, want %+v", i, r.Scores[i], s)
		}
	}
	ids := make([]string, 0, len(r.Failing))
	for _, a := range r.Failing {
		ids = append(ids, a.ID)
	}
	if got := strings.Join(ids, ","); got != "cls,lcp,canonical" {
		t.Errorf("Failing = %s, want cls,lcp,canonical (worst first per category)", got)
	}
}

func TestParseErrors(t *testing.T) {
	for name, body := range map[string]string{
		"not JSON":      `{`,
		"API error":     `{"error": {"message": "Quota exceeded"}}`,
		"no lighthouse": `{}`,
	} {
		if _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: Parse() error = nil", name)
		}
	}
	_, err := Parse([]byte(`{"error": {"message": "Quota exceeded"}}`))
	if err == nil || err.Error() != "Quota exceeded" {
		t.Errorf("API error = %v, want the API message", err)
	}
}

func TestFormat(t *testing.T) {
	r, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	r.Strategy = "mobile"
	got := Format(r)
	for _, want := range []string{
		"https://learn.keyforge.cards/ (mobile, Lighthouse 12.8.2)\n",
		"  Performance 87 · Accessibility 100 · SEO 90\n",
		"  performance:\n     20  Cumulative Layout Shift\n     60  Largest Contentful Paint (3.1 s)\n",
		"  seo:\n      0  Document has a valid rel=canonical\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Format() missing %q in:\n%s", want, got)
		}
	}
}

// server serves the sample and records the last query.
func server(t *testing.T, status int, body string) (*httptest.Server, *string) {
	t.Helper()
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &query
}

func TestNewClient(t *testing.T) {
	c := NewClient("k")
	if c.BaseURL != APIURL || c.Key != "k" || c.HTTP == nil {
		t.Errorf("NewClient() = %+v", c)
	}
}

func TestRun(t *testing.T) {
	srv, query := server(t, http.StatusOK, sample)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "secret"}
	r, raw, err := c.Run(context.Background(), "https://learn.keyforge.cards/", "desktop")
	if err != nil {
		t.Fatal(err)
	}
	if r.Strategy != "desktop" || string(raw) != sample {
		t.Errorf("Run() strategy = %q, raw length %d", r.Strategy, len(raw))
	}
	for _, want := range []string{"key=secret", "strategy=desktop", "category=performance", "category=seo", "url=https%3A%2F%2Flearn"} {
		if !strings.Contains(*query, want) {
			t.Errorf("query %q missing %q", *query, want)
		}
	}
}

func TestRunAPIError(t *testing.T) {
	srv, _ := server(t, http.StatusTooManyRequests, `{"error": {"message": "Quota exceeded"}}`)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k"}
	_, raw, err := c.Run(context.Background(), "https://x.test/", "mobile")
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") ||
		!strings.Contains(err.Error(), "Quota exceeded") {
		t.Errorf("Run() error = %v", err)
	}
	if raw == nil {
		t.Error("Run() dropped the raw body of a failed response")
	}
}

func TestRunBadBaseURL(t *testing.T) {
	c := Client{HTTP: http.DefaultClient, BaseURL: "http://bad\x7f", Key: "k"}
	if _, _, err := c.Run(context.Background(), "https://x.test/", "mobile"); err == nil {
		t.Error("Run() error = nil for a bad base URL")
	}
}

func TestRunTransportErrorHidesKey(t *testing.T) {
	srv, _ := server(t, http.StatusOK, sample)
	srv.Close()
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "topsecret"}
	_, _, err := c.Run(context.Background(), "https://x.test/", "mobile")
	if err == nil || strings.Contains(err.Error(), "topsecret") {
		t.Errorf("Run() error = %v, want an error without the key", err)
	}
}

// roundTrip is an http.RoundTripper from a function.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// errBody is a response body that fails to read.
type errBody struct{}

func (errBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }
func (errBody) Close() error             { return nil }

func TestRunTransportNotURLError(t *testing.T) {
	c := Client{
		HTTP: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: errBody{}}, nil
		})},
		BaseURL: "http://x.test",
		Key:     "k",
	}
	if _, _, err := c.Run(
		context.Background(),
		"https://x.test/",
		"mobile",
	); err == nil ||
		!strings.Contains(err.Error(), "read response") {
		t.Errorf("Run() error = %v, want a read error", err)
	}
}

func TestKey(t *testing.T) {
	ctx := context.Background()
	env := func(v string) func(string) string { return func(string) string { return v } }
	gcloud := func(out string, err error) Command {
		return func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "gcloud" ||
				!strings.Contains(strings.Join(args, " "), "--secret=pagespeed") {
				t.Errorf("ran %s %v", name, args)
			}
			return []byte(out), err
		}
	}
	never := func(context.Context, string, ...string) ([]byte, error) {
		t.Error("ran gcloud although the variable is set")
		return nil, nil
	}
	if k, err := Key(ctx, env("fromenv"), never); err != nil || k != "fromenv" {
		t.Errorf("env: Key() = %q, %v", k, err)
	}
	if k, err := Key(
		ctx,
		env(""),
		gcloud(`{"PAGESPEED_API_KEY":"fromsecret"}`, nil),
	); err != nil ||
		k != "fromsecret" {
		t.Errorf("secret: Key() = %q, %v", k, err)
	}
	for name, cmd := range map[string]Command{
		"gcloud fails": gcloud("", errors.New("denied")),
		"not JSON":     gcloud("plain", nil),
		"no key":       gcloud(`{"OTHER":"x"}`, nil),
	} {
		if _, err := Key(ctx, env(""), cmd); err == nil {
			t.Errorf("%s: Key() error = nil", name)
		}
	}
}

func TestExecCommand(t *testing.T) {
	out, err := ExecCommand(context.Background(), "sh", "-c", "printf hi")
	if err != nil || string(out) != "hi" {
		t.Errorf("ExecCommand() = %q, %v", out, err)
	}
	if _, err := ExecCommand(context.Background(), "sh", "-c", "exit 3"); err == nil {
		t.Error("ExecCommand() error = nil for a failing program")
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		"learn.keyforge.cards":                  "https://learn.keyforge.cards/",
		"https://learn.keyforge.cards/glossary": "https://learn.keyforge.cards/glossary",
		"http://localhost:8080":                 "http://localhost:8080/",
	} {
		if got, err := NormalizeURL(in); err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"https://", "https://%zz"} {
		if _, err := NormalizeURL(in); err == nil {
			t.Errorf("NormalizeURL(%q) error = nil", in)
		}
	}
}

func TestReportName(t *testing.T) {
	for in, want := range map[string]string{
		"https://learn.keyforge.cards/":            "learn.keyforge.cards-mobile.json",
		"https://learn.keyforge.cards/learn/setup": "learn.keyforge.cards_learn_setup-mobile.json",
		"http://localhost:8080/":                   "localhost_8080-mobile.json",
		"%zz":                                      "%zz-mobile.json",
	} {
		if got := ReportName(in, "mobile"); got != want {
			t.Errorf("ReportName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	srv, _ := server(t, http.StatusOK, sample)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k"}
	dir := filepath.Join(t.TempDir(), "reports")
	var out bytes.Buffer
	if err := Check(
		context.Background(),
		c,
		"https://learn.keyforge.cards/",
		dir,
		&out,
	); err != nil {
		t.Fatal(err)
	}
	for _, s := range Strategies {
		path := filepath.Join(dir, "learn.keyforge.cards-"+s+".json")
		if b, err := os.ReadFile(path); err != nil || string(b) != sample {
			t.Errorf("report %s: %v", path, err)
		}
		if !bytes.Contains(out.Bytes(), []byte("("+s+", Lighthouse")) ||
			!bytes.Contains(out.Bytes(), []byte(path)) {
			t.Errorf("output misses %s:\n%s", s, out.String())
		}
	}
}

func TestCheckErrors(t *testing.T) {
	ctx := context.Background()
	srv, _ := server(t, http.StatusOK, sample)
	good := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k"}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Check(
		ctx,
		good,
		"https://x.test/",
		filepath.Join(file, "sub"),
		io.Discard,
	); err == nil {
		t.Error("Check() error = nil when the report directory cannot be made")
	}

	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "x.test-mobile.json"), 0o750); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Check(ctx, good, "https://x.test/", dir, &out); err == nil {
		t.Error("Check() error = nil when a report cannot be written")
	}
	if !bytes.Contains(out.Bytes(), []byte("desktop")) {
		t.Error("Check() stopped after the first failure")
	}

	bad, _ := server(t, http.StatusTooManyRequests, `{"error": {"message": "Quota exceeded"}}`)
	c := Client{HTTP: bad.Client(), BaseURL: bad.URL, Key: "k"}
	err := Check(ctx, c, "https://x.test/", t.TempDir(), io.Discard)
	if err == nil || strings.Count(err.Error(), "Quota exceeded") != len(Strategies) {
		t.Errorf("Check() error = %v, want one error per strategy", err)
	}
}

func TestReportNameQuery(t *testing.T) {
	got := ReportName("https://gallery.keyforge.cards/?q=house%3Adis+power", "desktop")
	want := "gallery.keyforge.cards_q_house%3Adis_power-desktop.json"
	if got != want {
		t.Errorf("ReportName() = %q, want %q", got, want)
	}
}

func TestCheckAll(t *testing.T) {
	srv, _ := server(t, http.StatusOK, sample)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k"}
	// The sample fails two performance audits and the canonical audit; the
	// list ignores them all.
	list, err := ReadList(strings.NewReader("a.test\nb.test/card/1\nc.test/?q=x\n" +
		"ignore performance # slow test server\nignore canonical *.test/* # no canonical\n"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := CheckAll(context.Background(), c, list, t.TempDir(), 8, &out)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Reports) != 3*len(Strategies) || res.Failing != nil || res.Failed != nil ||
		res.Ignored != 3*3*len(Strategies) {
		t.Errorf("CheckAll() = %+v, want only reports and 18 ignored audits", res)
	}
	text := out.String()
	if !strings.Contains(text, "\nIgnored by the page list: 18\n") || strings.Contains(text, "Failing:") {
		t.Errorf("CheckAll() lists failing audits, but the list ignores them:\n%s", text)
	}
	a := strings.Index(text, "a.test-mobile.json")
	b := strings.Index(text, "b.test_card_1-mobile.json")
	cc := strings.Index(text, "c.test_q_x-mobile.json")
	if a < 0 || b < a || cc < b {
		t.Errorf("CheckAll() output is not in page order:\n%s", text)
	}
	// The sample has no best-practices score, so that column is -1. The
	// reports name the final URL of the sample.
	if !strings.Contains(text, "87   100    -1   90  desktop https://learn.keyforge.cards/") ||
		!strings.Contains(text, "87   100    -1   90  lowest") {
		t.Errorf("CheckAll() summary is wrong:\n%s", text)
	}
}

func TestCheckAllErrors(t *testing.T) {
	bad, _ := server(t, http.StatusTooManyRequests, `{"error": {"message": "Quota exceeded"}}`)
	c := Client{HTTP: bad.Client(), BaseURL: bad.URL, Key: "k"}
	var out bytes.Buffer
	list := List{Pages: []string{"https://x.test/", "https://y.test/"}}
	res, err := CheckAll(context.Background(), c, list, t.TempDir(), 0, &out)
	if err == nil || strings.Count(err.Error(), "Quota exceeded") != 2*len(Strategies) {
		t.Errorf("CheckAll() error = %v, want one error per page and strategy", err)
	}
	if len(res.Failed) != 2 || !strings.HasPrefix(res.Failed[1], "y.test/: ") {
		t.Errorf("CheckAll() Failed = %q, want one line per page", res.Failed)
	}
	if !bytes.Contains(out.Bytes(), []byte("https://y.test/\n  error:")) {
		t.Errorf("CheckAll() output misses the error of the second page:\n%s", out.String())
	}
	if bytes.Contains(out.Bytes(), []byte("lowest")) {
		t.Errorf("CheckAll() summary has a lowest row with no reports:\n%s", out.String())
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
