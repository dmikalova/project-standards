package atlas

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
)

const (
	password = "p@ss/word"
	dbURL    = "postgres://app:p%40ss%2Fword@db.example:5432/postgres"
)

// fake is a machine with a schema file, a config and canned command output.
type fake struct {
	files   map[string]string
	env     map[string]string
	secret  string
	plans   []string // each atlas schema diff returns the next plan
	fail    map[string]bool
	stdin   string
	calls   []string
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	applied bool
}

func newFake() *fake {
	return &fake{
		files: map[string]string{
			SchemaFile:         "schema {}",
			"mklv.config.json": `{"name": "keyforge-decks"}`,
		},
		env:    map[string]string{},
		secret: `{"DATABASE_URL_SESSION": "` + dbURL + `", "OTHER": 1}`,
		fail:   map[string]bool{},
	}
}

func (f *fake) Env() *Env {
	return &Env{
		Run:    f.run,
		Getenv: func(k string) string { return f.env[k] },
		ReadFile: func(name string) ([]byte, error) {
			if s, ok := f.files[name]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		},
		Stdin:  strings.NewReader(f.stdin),
		Stdout: &f.stdout,
		Stderr: &f.stderr,
	}
}

func (f *fake) run(_ context.Context, stdout, stderr io.Writer, name string, args ...string) error {
	call := name + " " + args[0]
	if name == "atlas" {
		call += " " + args[1]
	}
	f.calls = append(f.calls, call)
	if f.fail[call] && name != "atlas" {
		return errors.New("exit status 1")
	}
	if f.fail[call] {
		_, _ = io.WriteString(stderr, "cannot connect to "+dbURL+" as "+password+"\n")
		return errors.New("exit status 1 for " + dbURL)
	}
	switch call {
	case "git remote":
		_, _ = io.WriteString(stdout, "git@github.com:dmikalova/keyforge-chains.git\n")
	case "gcloud secrets":
		_, _ = io.WriteString(stdout, f.secret)
	case "atlas schema diff":
		plan := f.plans[0]
		if len(f.plans) > 1 {
			f.plans = f.plans[1:]
		}
		_, _ = io.WriteString(stdout, plan)
	case "atlas schema apply":
		f.applied = true
		_, _ = io.WriteString(stdout, "applied to "+dbURL+"\n")
	}
	return nil
}

func TestResolve(t *testing.T) {
	tests := []struct {
		name   string
		setup  func(*fake)
		schema string
		url    string
		err    string
	}{
		{name: "config name and secret", schema: "keyforge_decks", url: dbURL},
		{
			name:   "origin name",
			setup:  func(f *fake) { delete(f.files, "mklv.config.json") },
			schema: "keyforge_chains",
			url:    dbURL,
		},
		{
			name:   "config with no name",
			setup:  func(f *fake) { f.files["mklv.config.json"] = `{"kind": "cloudrun"}` },
			schema: "keyforge_chains",
			url:    dbURL,
		},
		{
			name:   "URL from the environment",
			setup:  func(f *fake) { f.env[URLKey] = "postgres://localhost/x" },
			schema: "keyforge_decks",
			url:    "postgres://localhost/x",
		},
		{
			name:  "no schema file",
			setup: func(f *fake) { delete(f.files, SchemaFile) },
			err:   "atlas: no db/schema.hcl",
		},
		{
			name:  "bad config",
			setup: func(f *fake) { f.files["mklv.config.json"] = "{" },
			err:   "atlas: mklv.config.json",
		},
		{
			name: "no name",
			setup: func(f *fake) {
				delete(f.files, "mklv.config.json")
				f.fail["git remote"] = true
			},
			err: "atlas: no name in mklv.config.json and no origin remote",
		},
		{
			name:  "secret not readable",
			setup: func(f *fake) { f.fail["gcloud secrets"] = true },
			err:   "atlas: set DATABASE_URL_SESSION or allow gcloud to read secret keyforge-decks-config",
		},
		{
			name:  "secret not JSON",
			setup: func(f *fake) { f.secret = dbURL },
			err:   "atlas: secret keyforge-decks-config is not a JSON object",
		},
		{
			name:  "secret with no URL",
			setup: func(f *fake) { f.secret = `{"DATABASE_URL": "x"}` },
			err:   "atlas: secret keyforge-decks-config has no DATABASE_URL_SESSION",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			if tt.setup != nil {
				tt.setup(f)
			}
			target, err := f.Env().Resolve(context.Background())
			if tt.err != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tt.err) {
					t.Fatalf("err = %v, want prefix %q", err, tt.err)
				}
				if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), dbURL) {
					t.Errorf("error shows the secret: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if target.schema != tt.schema || target.url != tt.url {
				t.Errorf("target = %s %s, want %s %s", target.schema, target.url, tt.schema, tt.url)
			}
		})
	}
}

func TestDiff(t *testing.T) {
	tests := []struct {
		name  string
		plans []string
		fail  string
		out   string
		err   string
	}{
		{name: "no changes", plans: []string{""}, out: "Schema keyforge_decks is up to date.\n"},
		{
			name:  "replacement",
			plans: []string{"ALTER TABLE t DROP CONSTRAINT c, ADD CONSTRAINT c CHECK (true);\n"},
			out: "Planned changes to schema keyforge_decks:\n" +
				"ALTER TABLE t DROP CONSTRAINT c, ADD CONSTRAINT c CHECK (true);\n" +
				"No destructive changes: CI applies this plan.\n",
		},
		{
			name:  "column dropped",
			plans: []string{"ALTER TABLE t DROP COLUMN c;"},
			out: "Planned changes to schema keyforge_decks:\nALTER TABLE t DROP COLUMN c;\n" +
				"Destructive changes that CI refuses:\n" +
				"  statement 1: drops column \"c\" of table \"t\"\n",
		},
		{
			name:  "plan not parsed",
			plans: []string{"'"},
			out:   "Planned changes to schema keyforge_decks:\n'\n",
			err:   "dbguard: unterminated ' quote",
		},
		{
			name:  "atlas fails",
			plans: []string{""},
			fail:  "atlas schema diff",
			err:   "atlas schema diff: exit status 1 for ***",
		},
		{name: "no target", fail: "gcloud secrets", err: "atlas: set DATABASE_URL_SESSION"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			f.plans = tt.plans
			f.fail[tt.fail] = true
			err := f.Env().Diff(context.Background())
			checkErr(t, err, tt.err)
			if f.stdout.String() != tt.out {
				t.Errorf("stdout\n got: %q\nwant: %q", f.stdout.String(), tt.out)
			}
			checkHidden(t, f)
		})
	}
}

func TestApply(t *testing.T) {
	const replace = "ALTER TABLE t DROP CONSTRAINT c, ADD CONSTRAINT c CHECK (true);"
	tests := []struct {
		name    string
		plans   []string
		stdin   string
		fail    string
		err     string
		applied bool
		calls   int
	}{
		{
			name:    "confirmed",
			plans:   []string{replace},
			stdin:   "keyforge_decks\n",
			applied: true,
			calls:   4,
		},
		{name: "no changes", plans: []string{""}, calls: 2},
		{
			name:  "not confirmed",
			plans: []string{replace},
			stdin: "yes\n",
			err:   "atlas: not confirmed",
			calls: 2,
		},
		{name: "no input", plans: []string{replace}, err: "atlas: not confirmed", calls: 2},
		{
			name:  "plan changed",
			plans: []string{replace, "DROP TABLE t;"},
			stdin: "keyforge_decks\n",
			err:   "atlas: the plan changed after it was shown",
			calls: 3,
		},
		{
			name:    "apply fails",
			plans:   []string{replace},
			stdin:   "keyforge_decks",
			fail:    "atlas schema apply",
			err:     "atlas schema apply: exit status 1 for ***",
			applied: false,
			calls:   4,
		},
		{
			name:  "plan fails",
			plans: []string{replace},
			fail:  "atlas schema diff",
			err:   "atlas schema diff",
			calls: 2,
		},
		{name: "no target", fail: "gcloud secrets", err: "atlas: set", calls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake()
			f.plans, f.stdin = tt.plans, tt.stdin
			f.fail[tt.fail] = true
			err := f.Env().Apply(context.Background())
			checkErr(t, err, tt.err)
			if f.applied != tt.applied {
				t.Errorf("applied = %v, want %v", f.applied, tt.applied)
			}
			if len(f.calls) != tt.calls {
				t.Errorf("calls = %q, want %d", f.calls, tt.calls)
			}
			checkHidden(t, f)
		})
	}
}

func TestApplyPlanFailsAgain(t *testing.T) {
	f := newFake()
	f.plans, f.stdin = []string{"DROP TABLE t;"}, "keyforge_decks\n"
	e := f.Env()
	run := e.Run
	diffs := 0
	e.Run = func(ctx context.Context, stdout, stderr io.Writer, name string, args ...string) error {
		if name == "atlas" && args[1] == "diff" {
			diffs++
			if diffs == 2 {
				return errors.New("lost connection")
			}
		}
		return run(ctx, stdout, stderr, name, args...)
	}
	checkErr(t, e.Apply(context.Background()), "atlas schema diff: lost connection")
}

func TestSecrets(t *testing.T) {
	got := secrets(dbURL)
	want := []string{dbURL, password, "p%40ss%2Fword"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("secrets = %q, want %q", got, want)
	}
	if got := secrets("postgres://app@host/db"); len(got) != 1 {
		t.Errorf("no password: secrets = %q", got)
	}
	if got := secrets("::"); len(got) != 1 {
		t.Errorf("bad URL: secrets = %q", got)
	}
}

func checkErr(t *testing.T, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Errorf("err = %v", err)
	case want != "" && (err == nil || !strings.HasPrefix(err.Error(), want)):
		t.Errorf("err = %v, want prefix %q", err, want)
	case err != nil && (strings.Contains(err.Error(), password) || strings.Contains(err.Error(), "p%40ss")):
		t.Errorf("error shows the password: %v", err)
	}
}

// checkHidden fails if any output shows the database URL or its password.
func checkHidden(t *testing.T, f *fake) {
	t.Helper()
	for _, out := range []string{f.stdout.String(), f.stderr.String()} {
		if strings.Contains(out, password) || strings.Contains(out, "p%40ss") ||
			strings.Contains(out, "db.example") {
			t.Errorf("output shows the secret: %q", out)
		}
	}
}

func TestLocal(t *testing.T) {
	e := Local()
	var out bytes.Buffer
	if err := e.Run(context.Background(), &out, io.Discard, "go", "env", "GOOS"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Error("go env GOOS printed nothing")
	}
}
