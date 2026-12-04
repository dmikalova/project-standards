// Package pagespeed runs Lighthouse on a public page through the PageSpeed
// Insights API and reports the category scores and the audits that lose
// points. The pagespeed mage namespace is its command line.
package pagespeed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"text/tabwriter"
	"time"
)

// Defaults for the API and the key.
const (
	// APIURL is the PageSpeed Insights v5 endpoint.
	APIURL = "https://www.googleapis.com/pagespeedonline/v5/runPagespeed"
	// KeyEnv overrides the key from Secret Manager.
	KeyEnv = "PAGESPEED_API_KEY"
	// SecretName is the Secret Manager secret that holds the key as JSON
	// ({"PAGESPEED_API_KEY": "..."}); infrastructure gcp/infra/baseline makes it.
	SecretName = "pagespeed"
	// SecretProject is the GCP project of the secret.
	SecretProject = "mklv-infrastructure"
)

// Categories are the Lighthouse categories every run scores, in report order.
var Categories = []string{"performance", "accessibility", "best-practices", "seo"}

// Strategies are the device profiles every check runs.
var Strategies = []string{"mobile", "desktop"}

// Client calls the PageSpeed Insights API.
type Client struct {
	// HTTP sends the requests. A run takes up to about a minute.
	HTTP *http.Client
	// BaseURL is the API endpoint, APIURL outside tests.
	BaseURL string
	// Key is the API key.
	Key string
	// Runs is how many times a check scores each page and strategy. It uses
	// the median of the runs. Less than 1 means 1.
	Runs int
	// QuotaWait is how long a check waits before it runs again after a
	// quota error, at most QuotaRetries times. 0 means no new try.
	QuotaWait time.Duration
}

// ErrQuota marks a run that the API refused with HTTP 429: the queries per
// minute are used up.
var ErrQuota = errors.New("quota exceeded")

// QuotaRetries is how many times a run tries again after a quota error.
const QuotaRetries = 3

// runWithRetry is Run that waits QuotaWait and tries again after a quota
// error.
func (c Client) runWithRetry(ctx context.Context, pageURL, strategy string) (Report, []byte, error) {
	for try := 0; ; try++ {
		r, raw, err := c.Run(ctx, pageURL, strategy)
		if !errors.Is(err, ErrQuota) || c.QuotaWait <= 0 || try == QuotaRetries {
			return r, raw, err
		}
		select {
		case <-ctx.Done():
			return Report{}, nil, fmt.Errorf("pagespeed: %w", ctx.Err())
		case <-time.After(c.QuotaWait):
		}
	}
}

// NewClient returns a client for the real API that scores each page and
// strategy Runs times.
func NewClient(key string) Client {
	return Client{
		HTTP:    &http.Client{Timeout: 3 * time.Minute},
		BaseURL: APIURL,
		Key:     key,
		Runs:    Runs,
		// The quota counts queries per minute.
		QuotaWait: time.Minute,
	}
}

// Score is one category's score, 0 to 100.
type Score struct {
	ID    string
	Title string
	Score int
}

// Audit is an audit that loses points in a category.
type Audit struct {
	Category string
	ID       string
	Title    string
	// Display is Lighthouse's short value, such as "2.1 s", or empty.
	Display string
	Score   int
}

// Report is the result of one run.
type Report struct {
	URL               string
	Strategy          string
	LighthouseVersion string
	Scores            []Score
	Failing           []Audit
	// Runs is how many runs Median merged into the report, or 0 for one run.
	Runs int
}

// response is the part of the API response a Report needs.
type response struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Lighthouse *struct {
		FinalURL   string `json:"finalDisplayedUrl"`
		Version    string `json:"lighthouseVersion"`
		Categories map[string]struct {
			Title     string   `json:"title"`
			Score     *float64 `json:"score"`
			AuditRefs []struct {
				ID     string  `json:"id"`
				Weight float64 `json:"weight"`
			} `json:"auditRefs"`
		} `json:"categories"`
		Audits map[string]struct {
			Title        string   `json:"title"`
			Score        *float64 `json:"score"`
			DisplayValue string   `json:"displayValue"`
		} `json:"audits"`
	} `json:"lighthouseResult"`
}

// Run runs Lighthouse on pageURL with the given strategy. It returns the
// report and the raw API response, which holds the full Lighthouse result.
func (c Client) Run(ctx context.Context, pageURL, strategy string) (Report, []byte, error) {
	q := url.Values{"url": {pageURL}, "strategy": {strategy}, "key": {c.Key}}
	for _, cat := range Categories {
		q.Add("category", cat)
	}
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		c.BaseURL+"?"+q.Encode(),
		http.NoBody,
	)
	if err != nil {
		return Report{}, nil, fmt.Errorf("pagespeed: %w", err)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		// The URL holds the key, so the error is reported without it.
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return Report{}, nil, fmt.Errorf("pagespeed: %s %s: %w", strategy, pageURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Report{}, nil, fmt.Errorf("pagespeed: read response: %w", err)
	}
	r, err := Parse(body)
	if err != nil && resp.StatusCode == http.StatusTooManyRequests {
		err = fmt.Errorf("%w: %w", ErrQuota, err)
	}
	if err != nil {
		return Report{}, body, fmt.Errorf(
			"pagespeed: %s %s (HTTP %d): %w",
			strategy,
			pageURL,
			resp.StatusCode,
			err,
		)
	}
	r.Strategy = strategy
	return r, body, nil
}

// Parse reads an API response into a Report. Failing audits are the weighted
// audits of each category with a score below 100, worst first.
func Parse(body []byte) (Report, error) {
	var resp response
	if err := json.Unmarshal(body, &resp); err != nil {
		return Report{}, fmt.Errorf("decode response: %w", err)
	}
	if resp.Error != nil {
		return Report{}, errors.New(resp.Error.Message)
	}
	lh := resp.Lighthouse
	if lh == nil {
		return Report{}, errors.New("response has no lighthouseResult")
	}
	r := Report{URL: lh.FinalURL, LighthouseVersion: lh.Version}
	for _, id := range Categories {
		cat, ok := lh.Categories[id]
		if !ok || cat.Score == nil {
			continue
		}
		r.Scores = append(r.Scores, Score{ID: id, Title: cat.Title, Score: percent(*cat.Score)})
		var failing []Audit
		for _, ref := range cat.AuditRefs {
			a, ok := lh.Audits[ref.ID]
			if ref.Weight == 0 || !ok || a.Score == nil || *a.Score >= 1 {
				continue
			}
			failing = append(failing, Audit{
				Category: id,
				ID:       ref.ID,
				Title:    a.Title,
				Display:  a.DisplayValue,
				Score:    percent(*a.Score),
			})
		}
		slices.SortStableFunc(failing, func(a, b Audit) int { return a.Score - b.Score })
		r.Failing = append(r.Failing, failing...)
	}
	return r, nil
}

// percent turns a 0..1 Lighthouse score into a rounded 0..100 score.
func percent(s float64) int {
	return int(s*100 + 0.5)
}

// Format writes a report as text: a score line, then the failing audits by
// category.
func Format(r Report) string {
	var b strings.Builder
	runs := ""
	if r.Runs > 1 {
		runs = fmt.Sprintf(", median of %d runs", r.Runs)
	}
	fmt.Fprintf(&b, "%s (%s, Lighthouse %s%s)\n", r.URL, r.Strategy, r.LighthouseVersion, runs)
	parts := make([]string, 0, len(r.Scores))
	for _, s := range r.Scores {
		parts = append(parts, fmt.Sprintf("%s %d", s.Title, s.Score))
	}
	b.WriteString("  " + strings.Join(parts, " · ") + "\n")
	last := ""
	for _, a := range r.Failing {
		if a.Category != last {
			fmt.Fprintf(&b, "  %s:\n", a.Category)
			last = a.Category
		}
		line := fmt.Sprintf("    %3d  %s", a.Score, a.Title)
		if a.Display != "" {
			line += " (" + a.Display + ")"
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// Command runs a program and returns its standard output.
type Command func(ctx context.Context, name string, args ...string) ([]byte, error)

// ExecCommand runs a real program.
func ExecCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// Key returns the API key: $PAGESPEED_API_KEY, else the pagespeed secret in
// Secret Manager, read with gcloud.
func Key(ctx context.Context, getenv func(string) string, run Command) (string, error) {
	if k := getenv(KeyEnv); k != "" {
		return k, nil
	}
	out, err := run(ctx, "gcloud", "secrets", "versions", "access", "latest",
		"--secret="+SecretName, "--project="+SecretProject)
	if err != nil {
		return "", fmt.Errorf(
			"pagespeed: set %s or allow gcloud to read secret %s: %w",
			KeyEnv,
			SecretName,
			err,
		)
	}
	var data map[string]string
	if err := json.Unmarshal(out, &data); err != nil {
		return "", fmt.Errorf("pagespeed: secret %s is not JSON: %w", SecretName, err)
	}
	k := data[KeyEnv]
	if k == "" {
		return "", fmt.Errorf("pagespeed: secret %s has no %s", SecretName, KeyEnv)
	}
	return k, nil
}

// NormalizeURL adds https:// to a bare host, such as "learn.keyforge.cards".
func NormalizeURL(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("pagespeed: %q is not a page URL", raw)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

// ReportName is the file name of a raw report: the host and path, then the
// strategy, such as "learn.keyforge.cards_glossary-mobile.json".
func ReportName(pageURL, strategy string) string {
	u, err := url.Parse(pageURL)
	name := pageURL
	if err == nil {
		name = u.Host + strings.TrimSuffix(u.Path, "/")
		if u.RawQuery != "" {
			name += "?" + u.RawQuery
		}
	}
	name = strings.NewReplacer(
		"/", "_", ":", "_", "?", "_", "&", "_", "=", "_", "+", "_",
	).Replace(name)
	return name + "-" + strategy + ".json"
}

// Check runs every strategy on pageURL, writes each raw response to dir and
// writes the formatted reports to out. It runs every strategy even after one
// fails, then returns the errors together.
func Check(ctx context.Context, c Client, pageURL, dir string, out io.Writer) error {
	_, err := checkPage(ctx, c, pageURL, dir, out)
	return err
}

// checkPage is Check that also returns the reports that it got.
func checkPage(
	ctx context.Context,
	c Client,
	pageURL, dir string,
	out io.Writer,
) ([]Report, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("pagespeed: %w", err)
	}
	var reports []Report
	var errs []error
	for _, strategy := range Strategies {
		// A failed run is an error only when no run of the strategy works.
		var runs []Report
		var raws [][]byte
		var runErrs []error
		for range max(1, c.Runs) {
			r, raw, err := c.runWithRetry(ctx, pageURL, strategy)
			if err != nil {
				runErrs = append(runErrs, err)
				continue
			}
			runs = append(runs, r)
			raws = append(raws, raw)
		}
		if len(runs) == 0 {
			errs = append(errs, errors.Join(runErrs...))
			continue
		}
		r, keep := Median(runs)
		raw := raws[keep]
		path := filepath.Join(dir, ReportName(pageURL, strategy))
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			errs = append(errs, fmt.Errorf("pagespeed: %w", err))
			continue
		}
		reports = append(reports, r)
		_, _ = fmt.Fprintf(out, "%s  full report: %s\n\n", Format(r), path)
	}
	return reports, errors.Join(errs...)
}

// Result is the outcome of CheckAll.
type Result struct {
	// Reports are the reports that CheckAll got, in page order.
	Reports []Report
	// Failing are the failing audits that the page list does not ignore.
	Failing []Finding
	// Ignored is the number of failing audits that the page list ignores.
	Ignored int
	// Failed holds one "page: error" line for each page that had an error.
	Failed []string
}

// CheckAll runs Check on each page of the list, at most workers pages at a
// time. It writes the output of each page in the order of the list, then a
// summary table with one row for each page and strategy, then the failing
// audits that the list does not ignore. It checks every page even after one
// fails. It returns an error when a page fails or an audit fails.
func CheckAll(
	ctx context.Context,
	c Client,
	list List,
	dir string,
	workers int,
	out io.Writer,
) (Result, error) {
	pages := list.Pages
	workers = max(1, min(workers, len(pages)))
	type result struct {
		text    bytes.Buffer
		reports []Report
		err     error
	}
	results := make([]result, len(pages))
	next := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for i := range next {
				r := &results[i]
				r.reports, r.err = checkPage(ctx, c, pages[i], dir, &r.text)
				if r.err != nil {
					_, _ = fmt.Fprintf(&r.text, "%s\n  error: %v\n\n", pages[i], r.err)
				}
			}
		})
	}
	for i := range pages {
		next <- i
	}
	close(next)
	wg.Wait()

	var res Result
	var errs []error
	for i := range results {
		r := &results[i]
		_, _ = out.Write(r.text.Bytes())
		res.Reports = append(res.Reports, r.reports...)
		failing, ignored := list.Check(pages[i], r.reports)
		res.Failing = append(res.Failing, failing...)
		res.Ignored += ignored
		if r.err != nil {
			errs = append(errs, r.err)
			res.Failed = append(res.Failed, ShortURL(pages[i])+": "+r.err.Error())
		}
	}
	_, _ = io.WriteString(out, Summary(res.Reports))
	_, _ = fmt.Fprintf(out, "\nIgnored by the page list: %d\n", res.Ignored)
	if len(res.Failing) > 0 {
		_, _ = io.WriteString(out, "Failing:\n")
		for _, f := range res.Failing {
			_, _ = io.WriteString(out, "  "+f.String()+"\n")
		}
		errs = append(errs, fmt.Errorf("pagespeed: %d audits fail", len(res.Failing)))
	}
	return res, errors.Join(errs...)
}

// Summary writes the scores of many reports as a table: one row for each
// report, one column for each category, then the lowest score of each
// column. A missing score shows as -1.
func Summary(reports []Report) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintln(w, "perf\ta11y\tbest\tseo\t\tpage")
	lowest := make([]int, len(Categories))
	for i := range lowest {
		lowest[i] = 100
	}
	for _, r := range reports {
		for i, id := range Categories {
			s := scoreOf(r, id)
			lowest[i] = min(lowest[i], s)
			_, _ = fmt.Fprintf(w, "%d\t", s)
		}
		_, _ = fmt.Fprintf(w, "\t%s %s\n", r.Strategy, r.URL)
	}
	if len(reports) > 0 {
		for _, s := range lowest {
			_, _ = fmt.Fprintf(w, "%d\t", s)
		}
		_, _ = fmt.Fprintln(w, "\tlowest")
	}
	_ = w.Flush()
	return "\n" + b.String()
}

// scoreOf returns a report's score in category id, or -1 if it has none.
func scoreOf(r Report, id string) int {
	for _, s := range r.Scores {
		if s.ID == id {
			return s.Score
		}
	}
	return -1
}
