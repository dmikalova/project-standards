package ci

import "github.com/dmikalova/project-standards/internal/checks"

// Every tool the targets run, pinned as a `go run` package@version, or as a
// release binary for oxfmt below. These are the only version pins for the
// shared checks (ADR 0004): bumping one here bumps every project on its next
// project-standards update.
const (
	// mage is the task runner itself. Projects run it with `go run`, and ci's own
	// import of the mage library is held to the same version (see
	// TestMageVersionMatchesGoMod).
	mage = "github.com/magefile/mage@v1.17.2"

	// golangciLint is the Go linter.
	golangciLint = "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0"

	// commitlint is the Go port of commitlint, which checks commit messages.
	commitlint = "github.com/conventionalcommit/commitlint@v0.12.0"

	// misspell checks spelling against a list of known misspellings.
	misspell = "github.com/golangci/misspell/cmd/misspell@v0.8.0"

	// goldmarkLint is a Go port of markdownlint.
	goldmarkLint = "github.com/mrueg/goldmark-lint/cmd/goldmark-lint@v0.5.3"

	// gitleaks finds secrets. The module declares the zricethezav path, so the
	// github.com/gitleaks path fails with go run.
	gitleaks = "github.com/zricethezav/gitleaks/v8@v8.30.1"

	// golines applies gofmt's formatting and shortens long lines.
	golines = "github.com/golangci/golines@v0.15.0"

	// goimports repairs imports after golangci-lint --fix: ruleguard's
	// suggested rewrites can introduce a package (bytes, io) without importing
	// it, which would leave ci:fix with a tree that does not build.
	goimports = "golang.org/x/tools/cmd/goimports@v0.50.0"

	// gci groups imports into standard, third-party and local-module sections,
	// which gofmt and golines do not do.
	gci = "github.com/daixiang0/gci@v0.14.0"

	// govulncheck reports known vulnerabilities the code reaches. ci:vuln fails
	// on them in every commit and CI run, and the conformance bot bumps each
	// affected module to its fixed version as a weekly backstop.
	govulncheck = "golang.org/x/vuln/cmd/govulncheck@v1.8.0"

	// lefthook runs the git hooks. ci:fix installs them with it when lefthook
	// is not on PATH, and ci:check names it in the install command it prints.
	lefthook = "github.com/evilmartians/lefthook/v2@v2.2.2"
)

// oxfmtRelease is the oxc release that the oxfmt assets download from.
const oxfmtRelease = "https://github.com/oxc-project/oxc/releases/download/oxfmt_v0.81.0/"

// oxfmt formats the files that are not Go or Markdown (ADR 0013). It is not a
// Go program, so it is a release binary, pinned with the SHA-256 of each
// platform's archive. The release publishes no checksum file; the sums are the
// digest field of each asset in the GitHub releases API. oxfmt is 0.x and its
// output changes between releases, so a bump can reformat every project: bump
// it on purpose, and run ci:fix here first.
var oxfmt = checks.Binary{
	Name:    "oxfmt",
	Version: "0.81.0",
	Assets: map[string]checks.Asset{
		"darwin/amd64": {
			URL:    oxfmtRelease + "oxfmt-x86_64-apple-darwin.tar.gz",
			SHA256: "ee2d9642b55248b4f289a4aef817d489e6a98f52b81931451a47247c0316af66",
			Member: "oxfmt-x86_64-apple-darwin",
		},
		"darwin/arm64": {
			URL:    oxfmtRelease + "oxfmt-aarch64-apple-darwin.tar.gz",
			SHA256: "4bc75fd3da9637d4a63ac692f91cf5b6d80157a835dff14c3a3f01e2a9b8ad7c",
			Member: "oxfmt-aarch64-apple-darwin",
		},
		"linux/amd64": {
			URL:    oxfmtRelease + "oxfmt-x86_64-unknown-linux-gnu.tar.gz",
			SHA256: "89872089d23a5dead28cccae65ebb3c370c2b4b32e75db43212b8e4730921d40",
			Member: "oxfmt-x86_64-unknown-linux-gnu",
		},
		"linux/arm64": {
			URL:    oxfmtRelease + "oxfmt-aarch64-unknown-linux-gnu.tar.gz",
			SHA256: "96c53506fcc9cdded4af60079101fe391331b4335fd83b9eb0b9833f0e764089",
			Member: "oxfmt-aarch64-unknown-linux-gnu",
		},
	},
}

// SharedTools pins the tools of the shared, language-independent checks. It is
// how the project-standards binary runs them with the same versions as these
// targets. It is not a setting: projects leave it as it is.
var SharedTools = checks.Tools{
	Commitlint:   commitlint,
	Gitleaks:     gitleaks,
	GoldmarkLint: goldmarkLint,
	Misspell:     misspell,
	Lefthook:     lefthook,
	Oxfmt:        oxfmt,
}

// shared runs the shared checks for the targets.
var shared = &checks.Checks{Tools: SharedTools, Label: "ci:", FixCommand: "mage ci:fix"}

// Govulncheck pins govulncheck for `project-standards conform`, so the binary
// runs it with the version pinned here. It is not a setting: projects leave it
// as it is.
const Govulncheck = govulncheck
