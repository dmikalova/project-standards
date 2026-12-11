// Package atlas plans and applies an app's database schema with the Atlas CLI,
// the same way as the cicd workflow, for the db mage targets. It reads the
// database URL from the app's config secret and keeps it out of all output.
package atlas

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"strings"

	"github.com/dmikalova/project-standards/internal/dbguard"
)

const (
	// SecretProject holds each app's <name>-config secret.
	SecretProject = "mklv-infrastructure"
	// URLKey is the config secret's key for the session-mode database URL,
	// which Atlas needs for its schema locks.
	URLKey = "DATABASE_URL_SESSION"
	// SchemaFile is the desired schema, relative to the project root.
	SchemaFile = "db/schema.hcl"
	// DevURL is the scratch database Atlas plans with. It needs Docker.
	DevURL = "docker://postgres/15/dev?search_path=public"
)

// A Command runs a program with the given output streams.
type Command func(ctx context.Context, stdout, stderr io.Writer, name string, args ...string) error

// ExecCommand runs a real program.
func ExecCommand(ctx context.Context, stdout, stderr io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd.Run()
}

// Env is what the targets need from the machine. Tests replace each part.
type Env struct {
	Run      Command
	Getenv   func(string) string
	ReadFile func(string) ([]byte, error)
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
}

// Local is the Env of the current process, in the project root.
func Local() *Env {
	return &Env{
		Run:      ExecCommand,
		Getenv:   os.Getenv,
		ReadFile: os.ReadFile,
		Stdin:    os.Stdin,
		Stdout:   os.Stdout,
		Stderr:   os.Stderr,
	}
}

// A Target is the database schema of one app.
type Target struct {
	url    string
	schema string
	secret []string
}

// Resolve finds the app's name, the same way as the detect action, and its
// database URL: $DATABASE_URL_SESSION if set, else the app's config secret.
func (e *Env) Resolve(ctx context.Context) (*Target, error) {
	if _, err := e.ReadFile(SchemaFile); err != nil {
		return nil, fmt.Errorf("atlas: no %s: %w", SchemaFile, err)
	}
	name, err := e.appName(ctx)
	if err != nil {
		return nil, err
	}
	u := e.Getenv(URLKey)
	if u == "" {
		if u, err = e.secretURL(ctx, name); err != nil {
			return nil, err
		}
	}
	// The schema name matches the Terraform convention: dashes become
	// underscores.
	return &Target{url: u, schema: strings.ReplaceAll(name, "-", "_"), secret: secrets(u)}, nil
}

// appName is the name in mklv.config.json, else the origin repository name.
func (e *Env) appName(ctx context.Context) (string, error) {
	if data, err := e.ReadFile("mklv.config.json"); err == nil {
		var cfg struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return "", fmt.Errorf("atlas: mklv.config.json: %w", err)
		}
		if cfg.Name != "" {
			return cfg.Name, nil
		}
	}
	var out bytes.Buffer
	if err := e.Run(ctx, &out, io.Discard, "git", "remote", "get-url", "origin"); err != nil {
		return "", fmt.Errorf("atlas: no name in mklv.config.json and no origin remote: %w", err)
	}
	return strings.TrimSuffix(path.Base(strings.TrimSpace(out.String())), ".git"), nil
}

// secretURL reads the database URL from the <name>-config secret. gcloud's
// own errors name the secret, never its value.
func (e *Env) secretURL(ctx context.Context, name string) (string, error) {
	secret := name + "-config"
	var out bytes.Buffer
	err := e.Run(ctx, &out, e.Stderr, "gcloud", "secrets", "versions", "access", "latest",
		"--secret="+secret, "--project="+SecretProject)
	if err != nil {
		return "", fmt.Errorf(
			"atlas: set %s or allow gcloud to read secret %s: %w",
			URLKey,
			secret,
			err,
		)
	}
	var cfg map[string]any
	if err := json.Unmarshal(out.Bytes(), &cfg); err != nil {
		return "", fmt.Errorf("atlas: secret %s is not a JSON object", secret)
	}
	u, _ := cfg[URLKey].(string)
	if u == "" {
		return "", fmt.Errorf("atlas: secret %s has no %s", secret, URLKey)
	}
	return u, nil
}

// secrets are the strings to hide: the URL, and its password as written and
// decoded.
func secrets(raw string) []string {
	s := []string{raw}
	if u, err := url.Parse(raw); err == nil && u.User != nil {
		if p, ok := u.User.Password(); ok && p != "" {
			s = append(s, p, url.UserPassword("", p).String()[1:])
		}
	}
	return s
}

// redact hides the target's secrets in text.
func (t *Target) redact(text string) string {
	for _, s := range t.secret {
		if s != "" {
			text = strings.ReplaceAll(text, s, "***")
		}
	}
	return text
}

// run runs atlas with the target's URL and keeps the URL out of the errors
// and the output it passes on. It returns atlas's standard output.
func (e *Env) run(ctx context.Context, t *Target, args ...string) (string, error) {
	var out, errOut bytes.Buffer
	err := e.Run(ctx, &out, &errOut, "atlas", args...)
	if s := t.redact(errOut.String()); s != "" {
		_, _ = io.WriteString(e.Stderr, s)
	}
	if err != nil {
		return "", errors.New(t.redact(fmt.Sprintf("atlas %s: %v", args[0]+" "+args[1], err)))
	}
	return t.redact(out.String()), nil
}

func (t *Target) common() []string {
	return []string{"--to", "file://" + SchemaFile, "--dev-url", DevURL, "--schema", t.schema}
}

// Plan returns the SQL that would bring the database to the schema file.
func (e *Env) Plan(ctx context.Context, t *Target) (string, error) {
	args := append([]string{"schema", "diff", "--from", t.url}, t.common()...)
	return e.run(ctx, t, append(args, "--format", `{{ sql . "  " }}`)...)
}

// Diff prints the plan and the destructive changes the cicd workflow would
// refuse.
func (e *Env) Diff(ctx context.Context) error {
	t, err := e.Resolve(ctx)
	if err != nil {
		return err
	}
	plan, err := e.Plan(ctx, t)
	if err != nil {
		return err
	}
	return e.show(t, plan)
}

// show prints a plan and its guard findings.
func (e *Env) show(t *Target, plan string) error {
	if strings.TrimSpace(plan) == "" {
		_, _ = fmt.Fprintf(e.Stdout, "Schema %s is up to date.\n", t.schema)
		return nil
	}
	_, _ = fmt.Fprintf(
		e.Stdout,
		"Planned changes to schema %s:\n%s\n",
		t.schema,
		strings.TrimRight(plan, "\n"),
	)
	findings, err := dbguard.Check(plan)
	if err != nil {
		return err
	}
	if len(findings) == 0 {
		_, _ = fmt.Fprintln(e.Stdout, "No destructive changes: CI applies this plan.")
		return nil
	}
	_, _ = fmt.Fprintln(e.Stdout, "Destructive changes that CI refuses:")
	for _, f := range findings {
		_, _ = fmt.Fprintln(e.Stdout, "  "+f.String())
	}
	return nil
}

// Apply prints the plan, asks for the schema name as confirmation, and
// applies the schema file. It stops if the plan changes after it was shown.
func (e *Env) Apply(ctx context.Context) error {
	t, err := e.Resolve(ctx)
	if err != nil {
		return err
	}
	plan, err := e.Plan(ctx, t)
	if err != nil {
		return err
	}
	if err := e.show(t, plan); err != nil || strings.TrimSpace(plan) == "" {
		return err
	}
	_, _ = fmt.Fprintf(e.Stdout, "Type %s to apply this plan: ", t.schema)
	answer, _ := bufio.NewReader(e.Stdin).ReadString('\n') // no input is a refusal
	if strings.TrimSpace(answer) != t.schema {
		return errors.New("atlas: not confirmed, nothing applied")
	}
	again, err := e.Plan(ctx, t)
	if err != nil {
		return err
	}
	if again != plan {
		return errors.New("atlas: the plan changed after it was shown, nothing applied; run again")
	}
	// The plan was shown and confirmed above, so Atlas does not ask again.
	args := append([]string{"schema", "apply", "--url", t.url}, t.common()...)
	out, err := e.run(ctx, t, append(args, "--auto-approve")...)
	_, _ = io.WriteString(e.Stdout, out)
	return err
}
