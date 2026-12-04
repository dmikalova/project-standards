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
			"min performance 90\nmin seo 100\n" +
			"https://gallery.keyforge.cards/?q=x noindex\n",
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []Page{
		{URL: "https://keyforge.cards/"},
		{URL: "https://decks.keyforge.cards/d/x"},
		{URL: "https://gallery.keyforge.cards/?q=x", NoIndex: true},
	}
	if len(got.Pages) != len(want) {
		t.Fatalf("ReadList() pages = %+v, want %+v", got.Pages, want)
	}
	for i, p := range want {
		if got.Pages[i] != p {
			t.Errorf("ReadList() page %d = %+v, want %+v", i, got.Pages[i], p)
		}
	}
	if len(got.Min) != 2 || got.Min["performance"] != 90 || got.Min["seo"] != 100 {
		t.Errorf("ReadList() Min = %v", got.Min)
	}
}

func TestReadListErrors(t *testing.T) {
	for _, in := range []string{
		"",
		"# only a comment\n",
		"http://%zz\n",
		"a.test nofollow\n",
		"a.test\nmin speed 90\n",
		"a.test\nmin performance\n",
		"a.test\nmin performance x\n",
		"a.test\nmin performance 101\n",
		"a.test\nmin performance -1\n",
	} {
		if _, err := ReadList(strings.NewReader(in)); err == nil {
			t.Errorf("ReadList(%q) error = nil", in)
		}
	}
	if _, err := ReadList(errReader{}); err == nil {
		t.Error("ReadList() error = nil when the read fails")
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

func TestListCheck(t *testing.T) {
	l := List{Min: map[string]int{"performance": 90, "best-practices": 100, "seo": 100}}
	reports := []Report{
		report("https://a.test/", "mobile", 89, 50, -1, 69),
		report("https://a.test/", "desktop", 90, 50, 100, 100),
	}
	var got []string
	for _, g := range l.Check(Page{URL: "https://a.test/"}, reports) {
		got = append(got, g.String())
	}
	want := []string{
		"mobile a.test/: performance 89 < 90",
		"mobile a.test/: best-practices -1 < 100",
		"mobile a.test/: seo 69 < 100",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Check() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	noindex := l.Check(Page{URL: "https://a.test/", NoIndex: true}, reports)
	if len(noindex) != 2 {
		t.Errorf("Check() of a noindex page = %v, want no SEO regression", noindex)
	}
	if got := (List{}).Check(Page{URL: "https://a.test/"}, reports); got != nil {
		t.Errorf("Check() with no minimum = %v, want nil", got)
	}
}

func TestCheckAllBelowMin(t *testing.T) {
	srv, _ := server(t, http.StatusOK, sample)
	c := Client{HTTP: srv.Client(), BaseURL: srv.URL, Key: "k"}
	list := List{
		Pages: []Page{{URL: "https://a.test/"}, {URL: "https://c.test/?q=x", NoIndex: true}},
		Min:   map[string]int{"performance": 90, "seo": 100},
	}
	var out bytes.Buffer
	res, err := CheckAll(context.Background(), c, list, t.TempDir(), 2, &out)
	// The sample scores performance 87 and SEO 90. The noindex page skips SEO.
	if err == nil || !strings.Contains(err.Error(), "6 scores are below the minimum") {
		t.Errorf("CheckAll() error = %v, want 6 scores below the minimum", err)
	}
	if len(res.Regressions) != 6 {
		t.Errorf("CheckAll() Regressions = %v", res.Regressions)
	}
	if !bytes.Contains(
		out.Bytes(),
		[]byte("\nBelow the minimum:\n  mobile a.test/: performance 87 < 90\n"),
	) {
		t.Errorf("CheckAll() output misses the scores below the minimum:\n%s", out.String())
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

func TestMarkdown(t *testing.T) {
	if got := Markdown(Result{}); got != "Each page meets the minimum scores.\n" {
		t.Errorf("Markdown() of an empty result = %q", got)
	}
	res := Result{
		Reports: []Report{
			report("https://a.test/", "mobile", 89, 100, 96, 100),
			report("https://a.test/", "desktop", 99, 95, 100, -1),
			report("https://b.test/x", "desktop", 100, 100, 100, 100),
		},
		Regressions: []Regression{
			{
				Page:     "https://a.test/",
				Strategy: "mobile",
				Category: "performance",
				Score:    89,
				Min:      90,
			},
		},
		Failed: []string{"c.test/: Quota exceeded"},
	}
	want := "**Below the minimum**\n" +
		"- mobile a.test/: performance 89 < 90\n" +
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
	if b, err := os.ReadFile(path); err != nil || !bytes.Contains(b, []byte("minimum")) {
		t.Errorf("WriteMarkdown() wrote %q, %v", b, err)
	}
	if err := WriteMarkdown(filepath.Join(path, "sub"), Result{}); err == nil {
		t.Error("WriteMarkdown() error = nil when the file cannot be written")
	}
}
