package checks

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeLefthook makes lookPath find lefthook at path, or not find it when path
// is empty, for the rest of the test.
func fakeLefthook(t *testing.T, path string) {
	t.Helper()
	saved := lookPath
	lookPath = func(name string) (string, error) {
		if name == "lefthook" && path != "" {
			return path, nil
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { lookPath = saved })
}

// lefthookScript writes a fake lefthook that installs both hooks the way the
// real one does, and returns its path.
func lefthookScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "lefthook")
	script := "#!/bin/sh\n[ \"$1\" = install ] || exit 1\n" +
		"for h in pre-commit commit-msg; do printf 'call_lefthook run %s\\n' \"$h\" > .git/hooks/$h; done\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeHooks writes each named hook with content.
func writeHooks(t *testing.T, content string, names ...string) {
	t.Helper()
	for _, name := range names {
		writeFiles(t, map[string]string{filepath.Join(".git", "hooks", name): content})
	}
}

func TestHooks(t *testing.T) {
	tests := []struct {
		name     string
		ci       string
		config   bool
		hooks    []string
		content  string
		lefthook bool
		want     []string // parts of the error; none means it passes
	}{
		{
			name: "installed", config: true, lefthook: true,
			hooks: []string{"pre-commit", "commit-msg"}, content: "call_lefthook run",
		},
		{
			name: "none installed", config: true, lefthook: true,
			want: []string{"not installed (pre-commit, commit-msg)", "run test fix"},
		},
		{
			name: "one missing", config: true, lefthook: true,
			hooks: []string{"pre-commit"}, content: "call_lefthook run",
			want: []string{"not installed (commit-msg)"},
		},
		{
			name: "another tool's hooks", config: true, lefthook: true,
			hooks: []string{"pre-commit", "commit-msg"}, content: "#!/bin/sh\nhusky\n",
			want: []string{"not installed (pre-commit, commit-msg)"},
		},
		{
			name: "lefthook not on PATH", config: true,
			hooks: []string{"pre-commit", "commit-msg"}, content: "call_lefthook run",
			want: []string{"lefthook is not on PATH", "go install lefthook@v0"},
		},
		{name: "no lefthook config", lefthook: true},
		{name: "in CI", ci: "true", config: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newRepo(t)
			t.Setenv("CI", tt.ci)
			if tt.config {
				writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
			}
			writeHooks(t, tt.content, tt.hooks...)
			path := ""
			if tt.lefthook {
				path = "/bin/lefthook"
			}
			fakeLefthook(t, path)

			var err error
			out := captureStdout(t, func() { err = testChecks.Hooks() })
			if len(tt.want) == 0 {
				if err != nil {
					t.Fatalf("Hooks() = %v, want nil", err)
				}
				return
			}
			for _, w := range tt.want {
				wantErr(t, err, w)
			}
			if strings.Contains(out, "installed\n") {
				t.Errorf("a failing check printed %q", out)
			}
		})
	}
}

func TestHooksOutsideRepository(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("CI", "")
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(mustGetwd(t)))
	writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
	fakeLefthook(t, "")
	if err := testChecks.Hooks(); err != nil {
		t.Errorf("Hooks() outside a repository = %v, want nil", err)
	}
}

func TestInstallHooksWithLefthookOnPath(t *testing.T) {
	newRepo(t)
	t.Setenv("CI", "")
	writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
	fakeLefthook(t, lefthookScript(t))
	calls := passGo(t)

	if err := testChecks.InstallHooks(); err != nil {
		t.Fatalf("InstallHooks() = %v", err)
	}
	if len(*calls) != 0 {
		t.Errorf("go run calls = %v, want none when lefthook is on PATH", *calls)
	}
	captureStdout(t, func() {
		if err := testChecks.Hooks(); err != nil {
			t.Errorf("Hooks() after InstallHooks() = %v", err)
		}
	})
}

func TestInstallHooksWithGoRun(t *testing.T) {
	newRepo(t)
	t.Setenv("CI", "")
	writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
	fakeLefthook(t, "")
	calls := passGo(t)

	if err := testChecks.InstallHooks(); err != nil {
		t.Fatalf("InstallHooks() = %v", err)
	}
	if len(*calls) != 1 || !slices.Equal((*calls)[0].args, []string{"lefthook@v0", "install"}) {
		t.Errorf("go run calls = %v, want one lefthook@v0 install", *calls)
	}
}

func TestInstallHooksFails(t *testing.T) {
	newRepo(t)
	t.Setenv("CI", "")
	writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
	fakeLefthook(t, "")
	fakeGo(t, func(goCall, io.Writer, io.Writer) int { return 1 })

	wantErr(t, testChecks.InstallHooks(), "lefthook install")
}

func TestInstallHooksSkips(t *testing.T) {
	tests := []struct {
		name   string
		ci     string
		config bool
	}{
		{name: "in CI", ci: "true", config: true},
		{name: "no lefthook config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			newRepo(t)
			t.Setenv("CI", tt.ci)
			if tt.config {
				writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
			}
			fakeLefthook(t, lefthookScript(t))
			calls := passGo(t)

			if err := testChecks.InstallHooks(); err != nil {
				t.Fatalf("InstallHooks() = %v", err)
			}
			if len(*calls) != 0 {
				t.Errorf("go run calls = %v, want none", *calls)
			}
			if _, err := os.Stat(filepath.Join(".git", "hooks", "pre-commit")); err == nil {
				t.Error("InstallHooks() installed a hook, want it to skip")
			}
		})
	}
}

// mustGetwd returns the working directory.
func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

func TestInstallHooksFailsWithLefthookOnPath(t *testing.T) {
	newRepo(t)
	t.Setenv("CI", "")
	writeFiles(t, map[string]string{"lefthook.jsonc": "{}\n"})
	path := filepath.Join(t.TempDir(), "lefthook")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeLefthook(t, path)

	wantErr(t, testChecks.InstallHooks(), "lefthook install")
}
