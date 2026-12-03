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
// # Key
//
// The API key comes from $PAGESPEED_API_KEY, else from the Secret Manager
// secret pagespeed in mklv-infrastructure, read with gcloud. The
// infrastructure stack gcp/infra/baseline makes the key and the secret.
package pagespeed

import (
	"context"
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
