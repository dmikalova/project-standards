//go:build mage

// project-standards dogfoods its own shared targets. Run `mage -l` to list them,
// and `mage ci:fix && mage ci:check` before calling work done.
package main

import (
	// mage:import ci
	"github.com/dmikalova/project-standards/ci"
	// mage:import pagespeed
	_ "github.com/dmikalova/project-standards/pagespeed"
)

func init() {
	ci.CoverGates = []ci.CoverGate{
		{Name: "actions", Test: "./internal/actions/", Count: "./internal/actions/"},
		{Name: "changelog", Test: "./internal/changelog/", Count: "./internal/changelog/"},
		{Name: "checks", Test: "./internal/checks/", Count: "./internal/checks/"},
		{Name: "conform", Test: "./internal/conform/", Count: "./internal/conform/"},
		{Name: "config", Test: "./internal/config/", Count: "./internal/config/"},
		{Name: "generate", Test: "./internal/generate/", Count: "./internal/generate/"},
		{Name: "pagespeed", Test: "./internal/pagespeed/", Count: "./internal/pagespeed/"},
		{Name: "compress", Test: "./web/compress/", Count: "./web/compress/"},
		{Name: "ratelimit", Test: "./web/ratelimit/", Count: "./web/ratelimit/"},
	}
}
