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
	"sync/atomic"
	"testing"
	"time"
)

func TestMedian(t *testing.T) {
	lcp := func(score int, display string) Audit {
		return Audit{
			Category: "performance",
			ID:       "lcp",
			Title:    "LCP",
			Score:    score,
			Display:  display,
		}
	}
	run := func(perf int, failing ...Audit) Report {
		return Report{
			URL:      "https://a.test/",
			Strategy: "mobile",
			Scores: []Score{
				{ID: "performance", Title: "Performance", Score: perf},
				{ID: "seo", Title: "SEO", Score: 100},
			},
			Failing: failing,
		}
	}
	contrast := Audit{Category: "accessibility", ID: "contrast", Score: 0}
	canonical := Audit{Category: "seo", ID: "canonical", Score: 0}
	runs := []Report{
		run(80, canonical, lcp(40, "4.4 s")),
		run(95, lcp(85, "2.7 s"), contrast),
		run(90, lcp(62, "3.1 s"), canonical, contrast),
	}
	got, keep := Median(runs)
	if keep != 2 {
		t.Errorf("Median() keeps run %d, want run 2 with the median performance", keep)
	}
	if got.Runs != 3 || len(got.Scores) != 2 || got.Scores[0].Score != 90 ||
		got.Scores[1] != (Score{ID: "seo", Title: "SEO", Score: 100}) {
		t.Errorf("Median() = %+v", got)
	}
	// lcp: 40, 85, 62 -> 62. contrast: 100, 0, 0 -> 0. canonical: 0, 100, 0 -> 0.
	want := []Audit{lcp(62, "3.1 s"), contrast, canonical}
	if len(got.Failing) != len(want) {
		t.Fatalf("Median() Failing = %+v, want %+v", got.Failing, want)
	}
	for i, a := range want {
		if got.Failing[i] != a {
			t.Errorf("Median() Failing[%d] = %+v, want %+v", i, got.Failing[i], a)
		}
	}

	// An audit that fails in one run of three passes.
	once, _ := Median([]Report{run(90, canonical), run(90), run(90)})
	if once.Failing != nil {
		t.Errorf("Median() keeps an audit that failed once: %+v", once.Failing)
	}
	// With no performance score, the first run is kept.
	if _, keep := Median([]Report{{Strategy: "mobile"}, {Strategy: "mobile"}}); keep != 0 {
		t.Errorf("Median() without performance keeps run %d, want 0", keep)
	}
}

func TestMedianValue(t *testing.T) {
	for _, c := range []struct {
		in   []int
		want int
	}{
		{[]int{5}, 5},
		{[]int{9, 1, 5}, 5},
		{[]int{4, 1}, 4},
	} {
		if got := median(c.in); got != c.want {
			t.Errorf("median(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestNewClientRuns(t *testing.T) {
	if c := NewClient("k"); c.Runs != Runs {
		t.Errorf("NewClient().Runs = %d, want %d", c.Runs, Runs)
	}
}

func TestCheckRuns(t *testing.T) {
	// Every third request fails: each strategy still has two good runs.
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1)%3 == 0 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error": {"message": "Quota exceeded"}}`)
			return
		}
		_, _ = io.WriteString(w, sample)
	}))
	t.Cleanup(srv.Close)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k", Runs: 3}
	dir := t.TempDir()
	var out bytes.Buffer
	if err := Check(context.Background(), c, "https://a.test/", dir, &out); err != nil {
		t.Fatalf("Check() error = %v, want none while a run of each strategy works", err)
	}
	if got := int(n.Load()); got != 3*len(Strategies) {
		t.Errorf("Check() made %d requests, want %d", got, 3*len(Strategies))
	}
	if !bytes.Contains(out.Bytes(), []byte("(mobile, Lighthouse 12.8.2, median of 2 runs)")) {
		t.Errorf("Check() output misses the run count:\n%s", out.String())
	}
	if b, err := os.ReadFile(
		filepath.Join(dir, "a.test-mobile.json"),
	); err != nil ||
		string(b) != sample {
		t.Errorf("Check() did not keep the median run: %v", err)
	}
}

// quotaServer answers HTTP 429 to the first fails requests, then the sample.
func quotaServer(t *testing.T, fails int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) <= fails {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error": {"message": "Quota exceeded"}}`)
			return
		}
		_, _ = io.WriteString(w, sample)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestRunWithRetry(t *testing.T) {
	ctx := context.Background()
	srv, n := quotaServer(t, 2)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k", QuotaWait: time.Millisecond}
	if _, _, err := c.runWithRetry(ctx, "https://a.test/", "mobile"); err != nil || n.Load() != 3 {
		t.Errorf("runWithRetry() error = %v after %d requests, want success after 3", err, n.Load())
	}

	srv, n = quotaServer(t, 100)
	c = Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k", QuotaWait: time.Millisecond}
	_, _, err := c.runWithRetry(ctx, "https://a.test/", "mobile")
	if !errors.Is(err, ErrQuota) || n.Load() != QuotaRetries+1 {
		t.Errorf("runWithRetry() error = %v after %d requests, want ErrQuota after %d",
			err, n.Load(), QuotaRetries+1)
	}

	// The context ends during the wait after the first quota error.
	cancelled, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	srv, n = quotaServer(t, 100)
	c = Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k", QuotaWait: time.Hour}
	if _, _, err := c.runWithRetry(cancelled, "https://a.test/", "mobile"); !errors.Is(
		err,
		context.DeadlineExceeded,
	) || n.Load() != 1 {
		t.Errorf("runWithRetry() error = %v after %d requests, want the deadline after 1",
			err, n.Load())
	}
}
