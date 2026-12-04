package pagespeed

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadList(t *testing.T) {
	got, err := ReadList(strings.NewReader(
		"# the sites\nkeyforge.cards\n\n  https://decks.keyforge.cards/d/x  \n" +
			"ignore is-crawlable gallery.keyforge.cards/?q=* # search pages are noindex\n" +
			"ignore performance   #  slow everywhere \n",
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://keyforge.cards/", "https://decks.keyforge.cards/d/x"}
	if strings.Join(got.Pages, " ") != strings.Join(want, " ") {
		t.Errorf("ReadList() pages = %q, want %q", got.Pages, want)
	}
	if len(got.Ignores) != 2 {
		t.Fatalf("ReadList() ignores = %+v", got.Ignores)
	}
	g := got.Ignores[0]
	if g.ID != "is-crawlable" || g.Pattern != "https://gallery.keyforge.cards/?q=*" ||
		g.Reason != "search pages are noindex" {
		t.Errorf("ReadList() ignore 0 = %+v", g)
	}
	if g := got.Ignores[1]; g.ID != "performance" || g.Pattern != "*" || g.Reason != "slow everywhere" {
		t.Errorf("ReadList() ignore 1 = %+v", g)
	}
}

func TestReadListErrors(t *testing.T) {
	for _, in := range []string{
		"",
		"# only a comment\n",
		"http://%zz\n",
		"a.test noindex\n",
		"a.test\nignore is-crawlable\n",
		"a.test\nignore is-crawlable #\n",
		"a.test\nignore # reason\n",
		"a.test\nignore is-crawlable a.test b.test # reason\n",
	} {
		if _, err := ReadList(strings.NewReader(in)); err == nil {
			t.Errorf("ReadList(%q) error = nil", in)
		}
	}
	if _, err := ReadList(errReader{}); err == nil {
		t.Error("ReadList() error = nil when the read fails")
	}
}

func TestIgnoreMatches(t *testing.T) {
	list, err := ReadList(strings.NewReader("a.test\n" +
		"ignore is-crawlable https://a.test/?q=* # search\n" +
		"ignore seo b.test # all SEO of b\n"))
	if err != nil {
		t.Fatal(err)
	}
	crawl := Audit{Category: "seo", ID: "is-crawlable"}
	canonical := Audit{Category: "seo", ID: "canonical"}
	for _, c := range []struct {
		page  string
		audit Audit
		want  bool
	}{
		{"https://a.test/?q=x", crawl, true},
		{"https://a.test/?q=", crawl, true},
		{"https://a.test/", crawl, false},
		{"https://a.test/?q=x", canonical, false},
		{"https://a.test/xq=x", crawl, false}, // ? and . are not wildcards
		{"https://b.test/", canonical, true},
		{"https://b.test/x", canonical, false},
	} {
		got := false
		for _, g := range list.Ignores {
			got = got || g.Matches(c.page, c.audit)
		}
		if got != c.want {
			t.Errorf("ignored(%s, %s) = %v, want %v", c.page, c.audit.ID, got, c.want)
		}
	}
}

func TestFails(t *testing.T) {
	for _, c := range []struct {
		audit Audit
		want  bool
	}{
		{Audit{Category: "performance", Score: 89}, true},
		{Audit{Category: "performance", Score: 90}, false},
		{Audit{Category: "seo", Score: 99}, true},
		{Audit{Category: "seo", Score: 100}, false},
	} {
		if got := Fails(c.audit); got != c.want {
			t.Errorf("Fails(%+v) = %v, want %v", c.audit, got, c.want)
		}
	}
}

func TestListCheck(t *testing.T) {
	list, err := ReadList(strings.NewReader("a.test\nignore canonical # no canonical\n"))
	if err != nil {
		t.Fatal(err)
	}
	reports := []Report{
		{Strategy: "mobile", Failing: []Audit{
			{Category: "performance", ID: "lcp", Score: 62, Display: "3.1 s"},
			{Category: "performance", ID: "cls", Score: 95},
			{Category: "seo", ID: "canonical", Score: 0},
		}},
		{Strategy: "desktop", Failing: []Audit{
			{Category: "accessibility", ID: "contrast", Score: 0},
		}},
	}
	failing, ignored := list.Check("https://a.test/", reports)
	var got []string
	for _, f := range failing {
		got = append(got, f.String())
	}
	want := []string{
		"mobile a.test/: performance/lcp 62 (3.1 s)",
		"desktop a.test/: accessibility/contrast 0",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") || ignored != 1 {
		t.Errorf("Check() = %q, %d; want %q, 1", got, ignored, want)
	}
}

func TestCheckAllFailing(t *testing.T) {
	srv, _ := server(t, http.StatusOK, sample)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k"}
	list, err := ReadList(strings.NewReader("a.test\nc.test/?q=x\n" +
		"ignore canonical c.test/?q=* # search pages\n"))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := CheckAll(context.Background(), c, list, t.TempDir(), 2, &out)
	// The sample fails lcp, cls and canonical on each run. The search page
	// ignores canonical.
	if err == nil || !strings.Contains(err.Error(), "10 audits fail") {
		t.Errorf("CheckAll() error = %v, want 10 failing audits", err)
	}
	if len(res.Failing) != 10 || res.Ignored != 2 {
		t.Errorf("CheckAll() Failing = %v, Ignored = %d", res.Failing, res.Ignored)
	}
	if !bytes.Contains(out.Bytes(), []byte("\nIgnored by the page list: 2\nFailing:\n"+
		"  mobile a.test/: performance/cls 20\n")) {
		t.Errorf("CheckAll() output misses the failing audits:\n%s", out.String())
	}
}

func TestShortURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.test/x?q=1": "a.test/x?q=1",
		"a.test":               "a.test",
	} {
		if got := ShortURL(in); got != want {
			t.Errorf("ShortURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// report is a report with the scores of the categories in order. A negative
// score leaves the category out.
func report(url, strategy string, scores ...int) Report {
	r := Report{URL: url, Strategy: strategy}
	for i, s := range scores {
		if s >= 0 {
			r.Scores = append(r.Scores, Score{ID: Categories[i], Score: s})
		}
	}
	return r
}

func TestMarkdown(t *testing.T) {
	if got := Markdown(Result{Ignored: 3}); got != "No audit fails. Ignored by the page list: 3.\n" {
		t.Errorf("Markdown() of an empty result = %q", got)
	}
	lcp := Audit{Category: "performance", ID: "lcp", Score: 62, Display: "3.1 s"}
	res := Result{
		Reports: []Report{
			report("https://a.test/", "mobile", 89, 100, 96, 100),
			report("https://a.test/", "desktop", 99, 95, 100, -1),
			report("https://b.test/x", "desktop", 100, 100, 100, 100),
		},
		Failing: []Finding{
			{Page: "https://a.test/", Strategy: "mobile", Audit: lcp},
			{Page: "https://a.test/", Strategy: "desktop", Audit: Audit{
				Category: "performance", ID: "lcp", Score: 80,
			}},
			{Page: "https://b.test/x", Strategy: "desktop", Audit: Audit{
				Category: "seo", ID: "canonical", Score: 0,
			}},
		},
		Ignored: 1,
		Failed:  []string{"c.test/: Quota exceeded"},
	}
	want := "**Failing (3)**\n" +
		"- a.test/ performance/lcp: mobile 62 (3.1 s), desktop 80\n" +
		"- b.test/x seo/canonical: desktop 0\n" +
		"Ignored by the page list: 1.\n" +
		"**Errors**\n" +
		"- c.test/: Quota exceeded\n" +
		"```\n" +
		" mob desk a11y best seo page\n" +
		"  89   99   95   96  -1 a.test/\n" +
		"  -1  100  100  100 100 b.test/x\n" +
		"```\n"
	if got := Markdown(res); got != want {
		t.Errorf("Markdown() =\n%s\nwant\n%s", got, want)
	}
}

func TestWriteMarkdown(t *testing.T) {
	if err := WriteMarkdown("", Result{}); err != nil {
		t.Errorf("WriteMarkdown(\"\") error = %v", err)
	}
	path := filepath.Join(t.TempDir(), "summary.md")
	if err := WriteMarkdown(path, Result{}); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Contains(b, []byte("No audit fails")) {
		t.Errorf("WriteMarkdown() wrote %q, %v", b, err)
	}
	if err := WriteMarkdown(filepath.Join(path, "sub"), Result{}); err == nil {
		t.Error("WriteMarkdown() error = nil when the file cannot be written")
	}
}
