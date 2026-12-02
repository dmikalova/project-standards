package checks

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// hookNames are the git hooks the base lefthook.jsonc defines. Each one must
// be installed for the commit gate to run.
var hookNames = []string{"pre-commit", "commit-msg"}

// lefthookConfigs are the file names lefthook reads its config from.
var lefthookConfigs = []string{
	"lefthook.jsonc", "lefthook.json", "lefthook.yml", "lefthook.yaml", "lefthook.toml",
	".lefthook.jsonc", ".lefthook.json", ".lefthook.yml", ".lefthook.yaml", ".lefthook.toml",
}

// lookPath finds a command on PATH. Tests replace it.
var lookPath = exec.LookPath

// hooksDir returns the git hooks directory when the hooks apply to the
// current directory: a git repository with a lefthook config, outside CI. CI
// runs every check itself and never commits, so it needs no hooks. ok is
// false when they do not apply.
func hooksDir() (dir string, ok bool) {
	if os.Getenv("CI") != "" {
		return "", false
	}
	dir, err := git("rev-parse", "--git-path", "hooks")
	if err != nil {
		return "", false // Not a git repository.
	}
	for _, name := range lefthookConfigs {
		if _, err := os.Stat(name); err == nil {
			return dir, true
		}
	}
	return "", false
}

// InstallHooks installs the lefthook git hooks, so every commit runs the
// pre-commit gate and the commit message lint. A fresh clone has the lefthook
// config but no hooks until something runs `lefthook install`; the fix
// command does that, so a project sets itself up on its first fix. It uses
// lefthook from PATH, or else the pinned version through go run. It does
// nothing in CI or without a lefthook config. Installing again is harmless.
func (c *Checks) InstallHooks() error {
	if _, ok := hooksDir(); !ok {
		return nil
	}
	if path, err := lookPath("lefthook"); err == nil {
		cmd := exec.Command(path, "install")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := run(cmd); err != nil {
			return fmt.Errorf("lefthook install: %w", err)
		}
		return nil
	}
	if _, err := GoRun(c.Tools.Lefthook, "install"); err != nil {
		return fmt.Errorf("lefthook install: %w", err)
	}
	return nil
}

// Hooks checks that the lefthook git hooks are installed and can run. A hook
// file that lefthook did not write, or no lefthook on PATH, fails: the hook
// script lefthook writes prints "Can't find lefthook in PATH" and lets the
// commit through, so the gate would silently not run. It never writes; the
// fix command installs the hooks. It passes in CI and without a lefthook
// config.
func (c *Checks) Hooks() error {
	dir, ok := hooksDir()
	if !ok {
		return nil
	}
	var missing []string
	for _, name := range hookNames {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Contains(data, []byte("lefthook")) {
			missing = append(missing, name)
		}
	}
	var problems []error
	if len(missing) > 0 {
		problems = append(problems, fmt.Errorf(
			"the git hooks are not installed (%s); run %s",
			strings.Join(missing, ", "), c.FixCommand,
		))
	}
	if _, err := lookPath("lefthook"); err != nil {
		problems = append(problems, fmt.Errorf(
			"lefthook is not on PATH, so the git hooks do nothing; install it with go install %s",
			c.Tools.Lefthook,
		))
	}
	if len(problems) > 0 {
		return errors.Join(problems...)
	}
	fmt.Printf("%s: the git hooks are installed\n", c.label("hooks"))
	return nil
}
