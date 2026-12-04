// Package pagespeed holds the shared mage target that scores a public page
// with Lighthouse through the PageSpeed Insights API, the same test that
// pagespeed.web.dev runs. A project imports it from its magefile:
//
//	//go:build mage
//
//	package main
//
//	import (
//		// mage:import pagespeed
//		"github.com/dmikalova/project-standards/pagespeed"
//	)
//
// which gives `mage pagespeed:check <url>`, for example
// `mage pagespeed:check learn.keyforge.cards`. It runs the mobile and the
// desktop profile and prints the performance, accessibility, best practices
// and SEO scores, then the audits that lose points. The full Lighthouse
// result of each run is saved as JSON in the system temporary directory, under
// pagespeed/.
//
// `mage pagespeed:pages <file>` scores every page of a page list file, four
// pages at a time, then prints a summary table of all the scores. A project
// that has many sites or page kinds keeps the list in its repo.
//
// # Page list
//
// The page list has one page URL or bare host on each line. Blank lines and
// lines that start with # are skipped. A line such as
//
//	min performance 90
//
// sets the minimum score of a category (performance, accessibility,
// best-practices or seo). A score below the minimum fails the run. Put
// "noindex" after the URL of a page that is noindex on purpose, such as a
// search page: the SEO minimum does not apply to it.
//
// If $PAGESPEED_SUMMARY names a file, Pages also writes a short Markdown
// summary there, even when the run fails. The pagespeed workflow posts it to
// Discord.
//
// # Key
//
// The API key comes from $PAGESPEED_API_KEY, else from the Secret Manager
// secret pagespeed in mklv-infrastructure, read with gcloud. The
// infrastructure stack gcp/infra/baseline makes the key and the secret.
package pagespeed

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	ps "github.com/dmikalova/project-standards/internal/pagespeed"
)

// Check scores a page on mobile and desktop and lists the audits that lose
// points. The URL can be a bare host, such as learn.keyforge.cards.
func Check(ctx context.Context, url string) error {
	page, err := ps.NormalizeURL(url)
	if err != nil {
		return err
	}
	key, err := ps.Key(ctx, os.Getenv, ps.ExecCommand)
	if err != nil {
		return err
	}
	dir := filepath.Join(os.TempDir(), "pagespeed")
	return ps.Check(ctx, ps.NewClient(key), page, dir, os.Stdout)
}

// Workers is how many pages Pages checks at a time. Each page makes two API
// calls of up to about a minute.
const Workers = 4

// Pages scores every page of a page list file on mobile and desktop, then
// prints a summary table of all the scores and the scores below the minimum.
// See the package documentation for the file format. Put the pages that
// matter in the list: the home page, and also a detail page and a page with a
// query.
func Pages(ctx context.Context, file string) error {
	f, err := os.Open(filepath.Clean(file))
	if err != nil {
		return err
	}
	list, err := ps.ReadList(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	key, err := ps.Key(ctx, os.Getenv, ps.ExecCommand)
	if err != nil {
		return err
	}
	dir := filepath.Join(os.TempDir(), "pagespeed")
	res, err := ps.CheckAll(ctx, ps.NewClient(key), list, dir, Workers, os.Stdout)
	return errors.Join(err, ps.WriteMarkdown(os.Getenv(ps.SummaryEnv), res))
}
