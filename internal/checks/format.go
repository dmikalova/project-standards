package checks

import (
	"fmt"

	"github.com/dmikalova/project-standards/internal/generate"
)

// Format fails if oxfmt would change a file (ADR 0013). oxfmt formats the
// files that are not Go or Markdown, such as JavaScript, CSS, JSON, YAML, TOML
// and HTML. It writes nothing; FormatFix applies the changes. A Node or Deno
// project formats with its own tool, so Format does nothing there.
func (c *Checks) Format() error {
	args, ok, err := c.oxfmtArgs()
	if err != nil || !ok {
		return err
	}
	status, err := DownloadRun(c.Tools.Oxfmt, append([]string{"--check"}, args...)...)
	if status == 1 {
		return fmt.Errorf("oxfmt would format the files above (run %s)", c.FixCommand)
	}
	if err != nil {
		return fmt.Errorf("oxfmt failed (exit status %d): %w", status, err)
	}
	return nil
}

// FormatFix formats the files that Format checks, in place.
func (c *Checks) FormatFix() error {
	args, ok, err := c.oxfmtArgs()
	if err != nil || !ok {
		return err
	}
	if status, err := DownloadRun(c.Tools.Oxfmt, args...); err != nil {
		return fmt.Errorf("oxfmt failed (exit status %d): %w", status, err)
	}
	return nil
}

// oxfmtArgs returns the paths oxfmt formats, as oxfmt arguments, and whether
// the shared formatter applies to the project. oxfmt walks the project and
// skips what .gitignore and the generated .oxfmtrc.jsonc ignore. The
// arguments also exclude Markdown, which goldmark-lint owns, and the generated
// configs, which project-standards writes and Drift compares byte for byte.
func (c *Checks) oxfmtArgs() (args []string, ok bool, err error) {
	if !generate.Detect(".").SharedFormat() {
		fmt.Printf("%s: skipped: a Node or Deno project formats with its own tool\n",
			c.label("format"))
		return nil, false, nil
	}
	files, err := generatedFiles()
	if err != nil {
		return nil, false, err
	}
	// A project with nothing to format is not an error.
	args = []string{"--no-error-on-unmatched-pattern", ".", "!**/*.md"}
	for _, f := range files {
		args = append(args, "!"+f.Path)
	}
	return args, true, nil
}
