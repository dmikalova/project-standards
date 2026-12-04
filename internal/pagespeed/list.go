package pagespeed

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
)

// List is a page list: the pages to score and the failing audits to ignore.
type List struct {
	// Pages are the normalized page URLs.
	Pages []string
	// Ignores are the failing audits that do not fail the run.
	Ignores []Ignore
}

// Ignore is an ignore line of a page list: an audit or a whole category that
// may fail on the pages that match a URL pattern.
type Ignore struct {
	// ID is an audit ID, such as is-crawlable, or a category ID, such as seo.
	ID string
	// Pattern is the URL pattern. A * matches any text, also an empty text.
	Pattern string
	// Reason says why the audit may fail.
	Reason string
	match  *regexp.Regexp
}

// Matches reports whether the ignore applies to an audit of a page.
func (g Ignore) Matches(page string, a Audit) bool {
	return (g.ID == a.ID || g.ID == a.Category) && g.match.MatchString(page)
}

// PerformancePass is the lowest passing score of a performance audit. A
// metric such as Largest Contentful Paint has a continuous score that moves
// from run to run, so a performance audit fails only below 90, the score that
// Lighthouse shows as green. An audit of another category fails below 100.
const PerformancePass = 90

// ReadList reads a page list. It skips blank lines and lines that start with
// #. A line
//
//	ignore <audit or category> [<url pattern>] # <reason>
//
// lets an audit, or each audit of a category, fail on the pages that match
// the pattern. A * in the pattern matches any text. Without a pattern the
// line applies to every page. The reason is required. Each other line is a
// page URL or a bare host.
func ReadList(r io.Reader) (List, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return List{}, fmt.Errorf("pagespeed: %w", err)
	}
	var list List
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if fields[0] == "ignore" {
			g, err := readIgnore(line)
			if err != nil {
				return List{}, fmt.Errorf("pagespeed: %q: %w", strings.TrimSpace(line), err)
			}
			list.Ignores = append(list.Ignores, g)
			continue
		}
		if len(fields) > 1 {
			return List{}, fmt.Errorf("pagespeed: %q: want one URL on a line", strings.TrimSpace(line))
		}
		page, err := NormalizeURL(fields[0])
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

// readIgnore reads an ignore line.
func readIgnore(line string) (Ignore, error) {
	rule, reason, _ := strings.Cut(line, " #")
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return Ignore{}, errors.New("give a reason after #")
	}
	fields := strings.Fields(rule)
	if len(fields) < 2 || len(fields) > 3 {
		return Ignore{}, errors.New("want ignore <audit or category> [<url pattern>] # <reason>")
	}
	g := Ignore{ID: fields[1], Pattern: "*", Reason: reason}
	if len(fields) == 3 {
		g.Pattern = fields[2]
		if !strings.Contains(g.Pattern, "://") {
			g.Pattern = "https://" + g.Pattern
		}
		// A bare host matches its home page, as a bare host page line does.
		if !strings.Contains(ShortURL(g.Pattern), "/") {
			g.Pattern += "/"
		}
	}
	parts := strings.Split(g.Pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	g.match = regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
	return g, nil
}

// Finding is a failing audit of one run.
type Finding struct {
	Page     string
	Strategy string
	Audit    Audit
}

// String is the finding on one line, such as
// "mobile decks.keyforge.cards/: performance/largest-contentful-paint 62 (3.1 s)".
func (f Finding) String() string {
	s := fmt.Sprintf("%s %s: %s/%s %d",
		f.Strategy, ShortURL(f.Page), f.Audit.Category, f.Audit.ID, f.Audit.Score)
	if f.Audit.Display != "" {
		s += " (" + f.Audit.Display + ")"
	}
	return s
}

// Fails reports whether an audit fails: a performance audit below
// PerformancePass, any other audit below 100.
func Fails(a Audit) bool {
	if a.Category == "performance" {
		return a.Score < PerformancePass
	}
	return a.Score < 100
}

// Check returns the failing audits of a page's reports that no ignore line
// matches, and how many failing audits the ignore lines match.
func (l List) Check(page string, reports []Report) ([]Finding, int) {
	var out []Finding
	ignored := 0
	for _, r := range reports {
		for _, a := range r.Failing {
			if !Fails(a) {
				continue
			}
			if slices.ContainsFunc(l.Ignores, func(g Ignore) bool { return g.Matches(page, a) }) {
				ignored++
				continue
			}
			out = append(out, Finding{Page: page, Strategy: r.Strategy, Audit: a})
		}
	}
	return out, ignored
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
// failing audits, the number of ignored audits and the errors first, then a
// table with one row for each page. The failing audits are grouped by page
// and audit. The table has the mobile and the desktop performance, and the
// lowest score of the two runs in each other category. A missing score shows
// as -1.
func Markdown(res Result) string {
	var b strings.Builder
	if len(res.Failing) > 0 {
		fmt.Fprintf(&b, "**Failing (%d)**\n", len(res.Failing))
		writeFailing(&b, res.Failing)
	} else {
		b.WriteString("No audit fails. ")
	}
	fmt.Fprintf(&b, "Ignored by the page list: %d.\n", res.Ignored)
	if len(res.Failed) > 0 {
		b.WriteString("**Errors**\n")
		for _, f := range res.Failed {
			b.WriteString("- " + f + "\n")
		}
	}
	if len(res.Reports) == 0 {
		return b.String()
	}
	b.WriteString("```\n")
	t := tabwriter.NewWriter(&b, 0, 0, 1, ' ', tabwriter.AlignRight)
	_, _ = fmt.Fprintln(t, "mob\tdesk\ta11y\tbest\tseo\t\tpage")
	for _, w := range pageRows(res.Reports) {
		_, _ = fmt.Fprintf(t, "%d\t%d\t%d\t%d\t%d\t\t%s\n",
			w.mobile, w.desktop, w.other[0], w.other[1], w.other[2], ShortURL(w.url))
	}
	_ = t.Flush()
	b.WriteString("```\n")
	return b.String()
}

// writeFailing writes one line for each page and audit, with the score of
// each strategy, such as
// "- decks.keyforge.cards/ performance/largest-contentful-paint: mobile 62 (3.1 s)".
func writeFailing(b *strings.Builder, failing []Finding) {
	type key struct{ page, category, id string }
	var order []key
	runs := map[key][]string{}
	for _, f := range failing {
		k := key{f.Page, f.Audit.Category, f.Audit.ID}
		if _, ok := runs[k]; !ok {
			order = append(order, k)
		}
		run := fmt.Sprintf("%s %d", f.Strategy, f.Audit.Score)
		if f.Audit.Display != "" {
			run += " (" + f.Audit.Display + ")"
		}
		runs[k] = append(runs[k], run)
	}
	for _, k := range order {
		fmt.Fprintf(b, "- %s %s/%s: %s\n",
			ShortURL(k.page), k.category, k.id, strings.Join(runs[k], ", "))
	}
}

// pageRows groups reports into one table row for each page, in report order.
func pageRows(reports []Report) []*pageRow {
	var rows []*pageRow
	for _, r := range reports {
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
	return rows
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
