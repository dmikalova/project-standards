package tofuvalidate

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

const secretFile = `{
	"ACCOUNT_ID": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:str]",
	"key_base64": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:str]",
	"API_TOKEN": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:str]",
	"port": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:int]",
	"on": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:bool]",
	"users": [{"name": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:str]"}],
	"note_unencrypted": "plain",
	"sops": {"mac": "ENC[AES256_GCM,data:x,iv:x,tag:x,type:str]"}
}`

// A fakeTools runs the real git and fakes the other tools. A stack validates
// when its directory has a .terraform directory and no file named broken.
type fakeTools struct {
	mu     sync.Mutex
	stacks string
	fail   string // the "name arg" that fails
	calls  []string
	envs   map[string][]string
}

func (f *fakeTools) run(c Command) (string, error) {
	if c.Name == "git" {
		return Exec(c)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	call := c.Name + " " + c.Args[0]
	f.calls = append(f.calls, call)
	f.envs[c.Name] = c.Env
	if call == f.fail {
		return "", errors.New("boom")
	}
	switch call {
	case "terramate list":
		return f.stacks, nil
	case "tofu init":
		return "", os.MkdirAll(filepath.Join(c.Dir, dataDir), 0o700)
	case "tofu validate":
		if _, err := os.Stat(filepath.Join(c.Dir, dataDir)); err != nil {
			return "", errors.New("not initialized")
		}
		if _, err := os.Stat(filepath.Join(c.Dir, "broken")); err == nil {
			return "", errors.New("bad reference")
		}
	}
	return "", nil
}

func (f *fakeTools) count(call string) int {
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// project makes a git repository with two stacks and a secret.
func project(t *testing.T) (dir string, tools *fakeTools) {
	t.Helper()
	for _, name := range gitLocation {
		// Setenv restores the value after the test; git must not see it here.
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	dir = t.TempDir()
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	write(t, dir, "a/main.tf", "")
	write(t, dir, "b/main.tf", "")
	write(t, dir, "secrets/x.sops.json", secretFile)
	return dir, &fakeTools{stacks: "a\nb\n", envs: map[string][]string{}}
}

func mirrorOf(dir string) string {
	return filepath.Join(dir, ".git", "project-standards", "tofu-validate", "mirror")
}

func TestRun(t *testing.T) {
	dir, tools := project(t)
	t.Setenv("SOPS_AGE_KEY_FILE", "/real/key")
	var out bytes.Buffer
	if err := Run(dir, &out, tools.run); err != nil {
		t.Fatalf("Run: %v\n%s", err, out.String())
	}
	if got := tools.count("tofu init"); got != 2 {
		t.Errorf("first run: %d inits, want 2", got)
	}
	data, err := os.ReadFile(filepath.Join(mirrorOf(dir), "secrets", "x.sops.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("ENC[")) {
		t.Errorf("the mirror has a real encrypted value: %s", data)
	}
	hasKey := func(entry string) bool { return strings.HasPrefix(entry, "SOPS_AGE_KEY=AGE-SECRET-KEY-") }
	if !slices.ContainsFunc(tools.envs["tofu"], hasKey) {
		t.Error("tofu did not get the key of the run")
	}
	if slices.Contains(tools.envs["tofu"], "SOPS_AGE_KEY_FILE=/real/key") {
		t.Error("tofu got the SOPS key of the caller")
	}

	if err := os.Remove(filepath.Join(dir, "a", "main.tf")); err != nil {
		t.Fatal(err)
	}
	if err := Run(dir, &out, tools.run); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if got := tools.count("tofu init"); got != 2 {
		t.Errorf("second run initialized again: %d inits, want 2", got)
	}
	if _, err := os.Stat(filepath.Join(mirrorOf(dir), "a", "main.tf")); err == nil {
		t.Error("the mirror kept a deleted file")
	}
}

func TestRunReportsEveryBrokenStack(t *testing.T) {
	dir, tools := project(t)
	write(t, dir, "a/broken", "")
	write(t, dir, "b/broken", "")
	var out bytes.Buffer
	err := Run(dir, &out, tools.run)
	if err == nil || !strings.Contains(err.Error(), "a, b") {
		t.Fatalf("Run = %v, want both stacks", err)
	}
	if got := bytes.Count(out.Bytes(), []byte("bad reference")); got != 2 {
		t.Errorf("output has %d messages, want 2:\n%s", got, out.String())
	}
}

func TestRunFails(t *testing.T) {
	tests := []struct {
		name, fail, stacks, secret, want string
	}{
		{name: "terramate", fail: "terramate list", want: "terramate list"},
		{name: "no stacks", stacks: "\n", want: "no stacks"},
		{name: "sops", fail: "sops --config", want: "sops encrypt x.sops.json"},
		{name: "init", fail: "tofu init", want: "tofu validate failed"},
		{name: "plaintext secret", secret: `{"a": "b"}`, want: "no sops metadata"},
		{name: "invalid secret", secret: `{`, want: "x.sops.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, tools := project(t)
			tools.fail = tt.fail
			if tt.stacks != "" {
				tools.stacks = tt.stacks
			}
			if tt.secret != "" {
				write(t, dir, "secrets/x.sops.json", tt.secret)
			}
			err := Run(dir, &bytes.Buffer{}, tools.run)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Run = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestStandIn(t *testing.T) {
	data, err := standIn([]byte(secretFile))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"ACCOUNT_ID":       dummyText,
		"key_base64":       dummyBase64,
		"API_TOKEN":        dummyToken,
		"port":             0.0,
		"on":               false,
		"users":            []any{map[string]any{"name": dummyText}},
		"note_unencrypted": "plain",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("standIn = %v, want %v", got, want)
	}
}

func TestToolEnv(t *testing.T) {
	got := toolEnv(
		[]string{
			"HOME=/h",
			"GIT_DIR=.git",
			"GIT_INDEX_FILE=i",
			"SOPS_KMS_ARN=k",
			"TF_PLUGIN_CACHE_DIR=",
		},
		"/p",
	)
	if want := []string{"HOME=/h", "TF_PLUGIN_CACHE_DIR=/p"}; !slices.Equal(got, want) {
		t.Errorf("toolEnv = %v, want %v", got, want)
	}
	set := []string{"TF_PLUGIN_CACHE_DIR=/own"}
	if got := toolEnv(set, "/p"); !slices.Equal(got, set) {
		t.Errorf("toolEnv = %v, want the cache of the caller", got)
	}
}
