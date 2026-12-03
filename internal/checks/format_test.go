package checks

import (
	"strings"
	"testing"
)

// oxfmtChecks moves the test into a new project directory and returns Checks
// whose oxfmt is the fake tool, and the count of its downloads.
func oxfmtChecks(t *testing.T) *Checks {
	t.Helper()
	t.Chdir(t.TempDir())
	b, _ := fakeRelease(t, tarGz(t, map[string]string{"tool-bin": fakeScript}))
	c := *testChecks
	c.Tools.Oxfmt = b
	return &c
}

func TestFormat(t *testing.T) {
	c := oxfmtChecks(t)
	var err error
	out := captureStdout(t, func() { err = c.Format() })
	if err != nil {
		t.Fatal(err)
	}
	want := "args: --check --no-error-on-unmatched-pattern . !**/*.md !.commitlint.yaml " +
		"!.gitleaks.toml !.markdownlint-cli2.yaml !.oxfmtrc.jsonc\n"
	if out != want {
		t.Errorf("oxfmt ran with %q, want %q", out, want)
	}

	t.Setenv("FAKE_EXIT", "1")
	captureStdout(t, func() { err = c.Format() })
	wantErr(t, err, "oxfmt would format the files above (run test fix)")

	t.Setenv("FAKE_EXIT", "2")
	captureStdout(t, func() { err = c.Format() })
	wantErr(t, err, "oxfmt failed (exit status 2)")
}

func TestFormatFix(t *testing.T) {
	c := oxfmtChecks(t)
	writeFiles(t, map[string]string{"go.mod": "module x\n"})
	var err error
	out := captureStdout(t, func() { err = c.FormatFix() })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "args: --no-error-on-unmatched-pattern . !**/*.md ") ||
		!strings.Contains(out, " !.golangci.yaml ") {
		t.Errorf("oxfmt ran with %q", out)
	}

	t.Setenv("FAKE_EXIT", "2")
	captureStdout(t, func() { err = c.FormatFix() })
	wantErr(t, err, "oxfmt failed (exit status 2)")
}

func TestFormatSkipsOwnFormatter(t *testing.T) {
	for _, file := range []string{"package.json", "deno.json"} {
		c := oxfmtChecks(t)
		writeFiles(t, map[string]string{file: "{}"})
		for _, step := range []func() error{c.Format, c.FormatFix} {
			var err error
			out := captureStdout(t, func() { err = step() })
			if err != nil || out != "test format: skipped: a Node or Deno project formats "+
				"with its own tool\n" {
				t.Errorf("with %s: err = %v, output %q", file, err, out)
			}
		}
	}
}

func TestFormatBadConfig(t *testing.T) {
	c := oxfmtChecks(t)
	writeFiles(t, map[string]string{"mklv.config.json": "{"})
	wantErr(t, c.Format(), "mklv.config.json")
	wantErr(t, c.FormatFix(), "mklv.config.json")
}
