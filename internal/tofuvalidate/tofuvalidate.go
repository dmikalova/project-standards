// Package tofuvalidate runs `tofu validate` in every Terramate stack without
// access to the secrets of the project.
//
// A stack reads its secrets with provider::sops::file, a function that tofu
// calls during validation, so validation needs files that decrypt. This package
// copies the project to a mirror and puts a stand-in in place of each SOPS
// file: the same keys with dummy values, encrypted to an age key that exists
// only for the run. The real files are never decrypted.
//
// The mirror is in the git directory and is kept between runs, so that only
// the first run downloads the providers and the modules.
package tofuvalidate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"filippo.io/age"
)

// parallelStacks limits how many stacks validate at the same time. Each one
// starts a process for every provider.
const parallelStacks = 4

// A Command is one program to run.
type Command struct {
	Dir  string
	Env  []string
	Name string
	Args []string
}

// A Runner runs a command and returns its standard output. Its error includes
// the standard error of the command.
type Runner func(Command) (string, error)

// Exec is the Runner that starts a process.
func Exec(c Command) (string, error) {
	cmd := exec.Command(c.Name, c.Args...)
	cmd.Dir, cmd.Env = c.Dir, c.Env
	out, err := cmd.Output()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		err = fmt.Errorf("%w\n%s", err, string(bytes.TrimSpace(exitErr.Stderr)))
	}
	return string(out), err
}

// Run validates every stack of the project in dir and writes the failures to
// out.
func Run(dir string, out io.Writer, run Runner) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	lines := func(name string, args ...string) ([]string, error) {
		text, err := run(Command{Dir: root, Env: os.Environ(), Name: name, Args: args})
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", name, args[0], err)
		}
		return strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == 0 }), nil
	}
	stacks, err := lines("terramate", "list")
	if err != nil {
		return err
	}
	if len(stacks) == 0 {
		return errors.New("terramate list found no stacks")
	}
	files, err := lines("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	gitDir, err := lines("git", "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}
	if len(gitDir) != 1 {
		return errors.New("git rev-parse did not print the git directory")
	}

	work := filepath.Join(gitDir[0], "project-standards", "tofu-validate")
	plugins := filepath.Join(work, "plugins")
	if err := os.MkdirAll(plugins, 0o700); err != nil {
		return err
	}
	unlock, err := lock(filepath.Join(work, "lock"))
	if err != nil {
		return err
	}
	defer unlock()

	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return err
	}
	env := toolEnv(os.Environ(), plugins)
	mirror := filepath.Join(work, "mirror")
	secrets, err := syncMirror(root, mirror, files)
	if err != nil {
		return err
	}
	if err := encrypt(work, mirror, secrets, identity.Recipient().String(), env, run); err != nil {
		return err
	}
	env = append(env, "SOPS_AGE_KEY="+identity.String())
	return validateStacks(mirror, stacks, env, out, run)
}

// lock waits until no other run uses the mirror. The worktrees of a clone
// share one git directory.
func lock(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return func() { _ = f.Close() }, nil
}

// gitLocation are the variables that git sets for a hook. With them, the git
// clone of a remote module would write to the repository of the hook.
var gitLocation = []string{
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_PREFIX",
	"GIT_COMMON_DIR",
	"GIT_OBJECT_DIRECTORY",
}

// toolEnv returns env for sops and tofu. It removes the SOPS settings of the
// caller, so only the key of this run can decrypt or encrypt.
func toolEnv(env []string, plugins string) []string {
	hasCache := false
	out := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, value, _ := strings.Cut(entry, "=")
		if name == "TF_PLUGIN_CACHE_DIR" {
			hasCache = value != ""
			return !hasCache
		}
		return strings.HasPrefix(name, "SOPS_") || slices.Contains(gitLocation, name)
	})
	if !hasCache {
		out = append(out, "TF_PLUGIN_CACHE_DIR="+plugins)
	}
	return out
}

// validateStacks validates every stack, even after one fails, so one run
// reports every finding.
func validateStacks(mirror string, stacks, env []string, out io.Writer, run Runner) error {
	errs := make([]error, len(stacks))
	next := make(chan int)
	var wg sync.WaitGroup
	for range parallelStacks {
		wg.Go(func() {
			for i := range next {
				errs[i] = validateStack(filepath.Join(mirror, stacks[i]), env, run)
			}
		})
	}
	for i := range stacks {
		next <- i
	}
	close(next)
	wg.Wait()

	var failed []string
	for i, err := range errs {
		if err != nil {
			_, _ = fmt.Fprintf(out, "%s: %v\n\n", stacks[i], err)
			failed = append(failed, stacks[i])
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("tofu validate failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// validateStack initializes the stack only when validation fails. Validation
// also fails when a provider or a module is missing or has the wrong version,
// so a pass needs no init.
func validateStack(dir string, env []string, run Runner) error {
	tofu := func(args ...string) error {
		_, err := run(Command{Dir: dir, Env: env, Name: "tofu", Args: args})
		return err
	}
	if tofu("validate", "-no-color") == nil {
		return nil
	}
	if err := tofu("init", "-backend=false", "-input=false", "-no-color"); err != nil {
		return fmt.Errorf("tofu init: %w", err)
	}
	return tofu("validate", "-no-color")
}
