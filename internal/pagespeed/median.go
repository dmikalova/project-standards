package pagespeed

import (
	"slices"
)

// Runs is how many times NewClient's client scores each page and strategy.
// Lighthouse scores move from run to run, so a check uses the median of the
// runs.
const Runs = 3

// Median merges the runs of one page and strategy into one report. Each
// category score and each audit score is the median of the runs. A run that
// does not list an audit as failing passed it, with 100. An audit's display
// value comes from a run with the median score. Median also returns the index
// of the run whose performance score is the median: its raw result is the one
// to keep.
func Median(runs []Report) (Report, int) {
	out := runs[0]
	out.Runs = len(runs)
	out.Scores = nil
	out.Failing = nil
	for _, id := range Categories {
		var vals []int
		title := ""
		for _, r := range runs {
			for _, s := range r.Scores {
				if s.ID == id {
					vals = append(vals, s.Score)
					title = s.Title
				}
			}
		}
		if len(vals) > 0 {
			out.Scores = append(out.Scores, Score{ID: id, Title: title, Score: median(vals)})
		}
	}

	type key struct{ category, id string }
	var order []key
	for _, r := range runs {
		for _, a := range r.Failing {
			if k := (key{a.Category, a.ID}); !slices.Contains(order, k) {
				order = append(order, k)
			}
		}
	}
	for _, k := range order {
		vals := make([]int, len(runs))
		var found []Audit
		for i, r := range runs {
			vals[i] = 100
			if j := slices.IndexFunc(r.Failing, func(a Audit) bool {
				return a.Category == k.category && a.ID == k.id
			}); j >= 0 {
				vals[i] = r.Failing[j].Score
				found = append(found, r.Failing[j])
			}
		}
		m := median(vals)
		if m >= 100 {
			continue
		}
		// The median is below 100, so a run that lists the audit has it.
		a := found[slices.IndexFunc(found, func(a Audit) bool { return a.Score == m })]
		out.Failing = append(out.Failing, a)
	}
	slices.SortStableFunc(out.Failing, func(a, b Audit) int {
		if c := slices.Index(
			Categories,
			a.Category,
		) - slices.Index(
			Categories,
			b.Category,
		); c != 0 {
			return c
		}
		return a.Score - b.Score
	})

	keep := 0
	if perf := scoreOf(out, Categories[0]); perf >= 0 {
		keep = slices.IndexFunc(
			runs,
			func(r Report) bool { return scoreOf(r, Categories[0]) == perf },
		)
	}
	return out, keep
}

// median returns the middle value, or the upper of the two middle values.
func median(vals []int) int {
	s := slices.Clone(vals)
	slices.Sort(s)
	return s[len(s)/2]
}
