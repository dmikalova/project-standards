package pagespeed

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// Page is one page of a page list.
type Page struct {
	// URL is the normalized page URL.
	URL string
	// NoIndex marks a page that is noindex on purpose, such as a search
	// page. The SEO minimum does not apply to it.
	NoIndex bool
}

// List is a page list: the pages to score and the minimum scores.
type List struct {
	Pages []Page
	// Min is the lowest good score of each category ID. A category with no
	// minimum is not checked.
	Min map[string]int
}

// NoIndexMarker follows the URL of a page that is noindex on purpose.
const NoIndexMarker = "noindex"

// ReadList reads a page list. It skips blank lines and lines that start with
// #. A line "min <category> <score>" sets the minimum score of a category,
// such as "min performance 90". Each other line is a page URL or a bare host,
// optionally followed by "noindex".
func ReadList(r io.Reader) (List, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return List{}, fmt.Errorf("pagespeed: %w", err)
	}
	list := List{Min: map[string]int{}}
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if fields[0] == "min" {
			if err := list.addMin(fields[1:]); err != nil {
				return List{}, fmt.Errorf("pagespeed: %q: %w", strings.TrimSpace(line), err)
			}
			continue
		}
		page, err := readPage(fields)
		if err != nil {
			return List{}, err
		}
		list.Pages = append(list.Pages, page)
	}
	if len(list.Pages) == 0 {
		return List{}, errors.New("pagespeed: the page list is empty")
	}
	return list, nil
}

// addMin reads the fields after "min": a category ID and a score.
func (l List) addMin(fields []string) error {
	if len(fields) != 2 || !slices.Contains(Categories, fields[0]) {
		return fmt.Errorf("want min <%s> <score>", strings.Join(Categories, "|"))
	}
	score, err := strconv.Atoi(fields[1])
	if err != nil || score < 0 || score > 100 {
		return errors.New("the score is not a number from 0 to 100")
	}
	l.Min[fields[0]] = score
	return nil
}

// readPage reads the fields of a page line: a URL and the markers.
func readPage(fields []string) (Page, error) {
	u, err := NormalizeURL(fields[0])
	if err != nil {
		return Page{}, err
	}
	page := Page{URL: u}
	for _, f := range fields[1:] {
		if f != NoIndexMarker {
			return Page{}, fmt.Errorf("pagespeed: %s: unknown marker %q", u, f)
		}
		page.NoIndex = true
	}
	return page, nil
}

// Regression is a score below the minimum.
type Regression struct {
	Page     string
	Strategy string
	Category string
	// Score is the score, or -1 when the run has no score in the category.
	Score int
	Min   int
}

// String is the regression on one line, such as
// "mobile gallery.keyforge.cards/: performance 84 < 90".
func (g Regression) String() string {
	return fmt.Sprintf("%s %s: %s %d < %d",
		g.Strategy, ShortURL(g.Page), g.Category, g.Score, g.Min)
}

// Check returns the scores of a page's reports that are below the minimum.
// The SEO minimum does not apply to a noindex page.
func (l List) Check(p Page, reports []Report) []Regression {
	var out []Regression
	for _, r := range reports {
		for _, id := range Categories {
			minimum, ok := l.Min[id]
			if !ok || (id == "seo" && p.NoIndex) {
				continue
			}
			if s := scoreOf(r, id); s < minimum {
				out = append(out, Regression{
					Page:     p.URL,
					Strategy: r.Strategy,
					Category: id,
					Score:    s,
					Min:      minimum,
				})
			}
		}
	}
	return out
}

// ShortURL is a page URL without the scheme, for tables and messages.
func ShortURL(page string) string {
	if _, rest, ok := strings.Cut(page, "://"); ok {
		return rest
	}
	return page
}

// pageRow is one row of the Markdown table.
type pageRow struct {
	url     string
	mobile  int
	desktop int
	// other is the lowest score of the runs in each category after
	// performance.
	other []int
}

// Markdown writes a result as a short Markdown message for a chat post: the
// scores below the minimum and the errors first, then a table with one row
// for each page. The table has the mobile and the desktop performance, and
// the lowest score of the two runs in each other category. A missing score
// shows as -1.
func Markdown(res Result) string {
	var b strings.Builder
	if len(res.Regressions) == 0 && len(res.Failed) == 0 {
		b.WriteString("Each page meets the minimum scores.\n")
	}
	if len(res.Regressions) > 0 {
		b.WriteString("**Below the minimum**\n")
		for _, g := range res.Regressions {
			b.WriteString("- " + g.String() + "\n")
		}
	}
	if len(res.Failed) > 0 {
		b.WriteString("**Errors**\n")
		for _, f := range res.Failed {
			b.WriteString("- " + f + "\n")
		}
	}
	if len(res.Reports) == 0 {
		return b.String()
	}
	var rows []*pageRow
	for _, r := range res.Reports {
		i := slices.IndexFunc(rows, func(w *pageRow) bool { return w.url == r.URL })
		if i < 0 {
			rows = append(rows, &pageRow{url: r.URL, mobile: -1, desktop: -1,
				other: []int{100, 100, 100}})
			i = len(rows) - 1
		}
		w := rows[i]
		if r.Strategy == "desktop" {
			w.desktop = scoreOf(r, Categories[0])
		} else {
			w.mobile = scoreOf(r, Categories[0])
		}
		for j, id := range Categories[1:] {
			w.other[j] = min(w.other[j], scoreOf(r, id))
		}
	}
	b.WriteString("```\n")
	t := tabwriter.NewWriter(&b, 0, 0, 1, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintln(t, "mob\tdesk\ta11y\tbest\tseo\t\tpage")
	for _, w := range rows {
		_, _ = fmt.Fprintf(t, "%d\t%d\t%d\t%d\t%d\t\t%s\n",
			w.mobile, w.desktop, w.other[0], w.other[1], w.other[2], ShortURL(w.url))
	}
	_ = t.Flush()
	b.WriteString("```\n")
	return b.String()
}

// SummaryEnv names the file that WriteMarkdown writes, such as a file that a
// CI step posts to chat.
const SummaryEnv = "PAGESPEED_SUMMARY"

// WriteMarkdown writes the Markdown of a result to path. An empty path writes
// nothing.
func WriteMarkdown(path string, res Result) error {
	if path == "" {
		return nil
	}
	if err := os.WriteFile(filepath.Clean(path), []byte(Markdown(res)), 0o600); err != nil {
		return fmt.Errorf("pagespeed: %w", err)
	}
	return nil
}
