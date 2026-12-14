// Package testdb starts a throwaway Postgres in Docker for the tests and the
// UI checks of an app with a db/schema.hcl. Each start makes a new container
// with a random password on a free local port, applies the schema with Atlas,
// and Stop removes the container. Nothing is kept between runs, so no test
// database needs to be set up or shared.
//
// A store test package uses Main from TestMain:
//
//	func TestMain(m *testing.M) {
//		os.Exit(testdb.Main(m, testdb.Options{
//			Schema: "keyforge_bingo",
//			Root:   "../..",
//			Env:    "KEYFORGE_BINGO_TEST_DATABASE_URL",
//		}))
//	}
//
// A magefile calls Start and Stop around its UI check.
//
// Docker must run. Atlas is the atlas binary on the PATH (CI installs it with
// ariga/setup-atlas), or else the arigaio/atlas image.
package testdb

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	// Image is the Postgres of the test database. Supabase runs Postgres 17.
	Image = "postgres:17-alpine"
	// AtlasImage is the Atlas CLI when the atlas binary is not on the PATH.
	AtlasImage = "arigaio/atlas:1.4.2"
	// SchemaFile is the desired schema, relative to the project root.
	SchemaFile = "db/schema.hcl"

	database = "app"
	label    = "project-standards.testdb"
)

// Options name the database of one app.
type Options struct {
	// Schema is the Postgres schema of db/schema.hcl, such as
	// "keyforge_bingo".
	Schema string
	// Root is the project root, the folder with db/schema.hcl. The default
	// is the current folder.
	Root string
	// Env is the variable that the tests read the database URL from. Main
	// sets it. If it is already set, Main uses that database and starts no
	// container.
	Env string
}

// DB is one running test database.
type DB struct {
	// URL is the connection URL, with the schema as the search path.
	URL string
	id  string
}

// Start runs a new Postgres container and applies the schema of the
// project. Call Stop when done.
func Start(ctx context.Context, o Options) (*DB, error) {
	if o.Schema == "" {
		return nil, errors.New("testdb: no schema name")
	}

	root, err := filepath.Abs(cmpOr(o.Root, "."))
	if err != nil {
		return nil, err
	}

	if _, err := os.Stat(filepath.Join(root, SchemaFile)); err != nil {
		return nil, fmt.Errorf("testdb: %w", err)
	}

	pw, err := password()
	if err != nil {
		return nil, err
	}

	id, err := docker(ctx, "run", "-d", "--rm", "--label", label,
		"-e", "POSTGRES_PASSWORD="+pw, "-e", "POSTGRES_DB="+database,
		"-p", "127.0.0.1::5432", Image)
	if err != nil {
		return nil, fmt.Errorf("testdb: start Postgres (is Docker running?): %w", err)
	}

	db := &DB{id: id}

	if err := db.setUp(ctx, root, pw, o.Schema); err != nil {
		db.Stop()

		return nil, err
	}

	return db, nil
}

func (db *DB) setUp(ctx context.Context, root, pw, schema string) error {
	port, err := docker(ctx, "port", db.id, "5432/tcp")
	if err != nil {
		return fmt.Errorf("testdb: the port of Postgres: %w", err)
	}

	host := strings.TrimSpace(strings.Split(port, "\n")[0])
	if _, _, err := net.SplitHostPort(host); err != nil {
		return fmt.Errorf("testdb: the port of Postgres is %q", port)
	}

	if err := db.ready(ctx); err != nil {
		return err
	}

	base := "postgres://postgres:" + pw + "@%s/" + database + "?sslmode=disable"
	if err := apply(
		ctx,
		root,
		db.id,
		fmt.Sprintf(base, host),
		fmt.Sprintf(base, "127.0.0.1:5432"),
		schema,
	); err != nil {
		return err
	}

	db.URL = fmt.Sprintf(base, host) + "&search_path=" + schema

	return nil
}

// ready waits until Postgres takes TCP connections. The first server of the
// image only listens on its socket, so a TCP check waits for the real one.
func (db *DB) ready(ctx context.Context) error {
	deadline := time.Now().Add(60 * time.Second)

	for time.Now().Before(deadline) {
		if _, err := docker(
			ctx,
			"exec",
			db.id,
			"pg_isready",
			"-h",
			"127.0.0.1",
			"-U",
			"postgres",
			"-d",
			database,
		); err == nil {
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}

	return errors.New("testdb: Postgres did not start in 60s")
}

// apply brings the empty database to db/schema.hcl. hostURL is the database
// from this machine, and innerURL from inside the container network.
func apply(ctx context.Context, root, id, hostURL, innerURL, schema string) error {
	args := []string{"schema", "apply", "--auto-approve", "--schema", schema}

	var (
		out []byte
		err error
	)

	if path, lookErr := exec.LookPath("atlas"); lookErr == nil {
		cmd := exec.CommandContext(
			ctx,
			path,
			append(args, "--url", hostURL, "--to", "file://"+SchemaFile)...)
		cmd.Dir = root
		out, err = cmd.CombinedOutput()
	} else {
		// The Atlas container shares the network of the Postgres container,
		// so 127.0.0.1:5432 is Postgres on every Docker host.
		_, err = docker(ctx, append([]string{"run", "--rm", "--network", "container:" + id,
			"-v", filepath.Join(root, "db") + ":/db:ro", AtlasImage},
			append(args, "--url", innerURL, "--to", "file:///"+SchemaFile)...)...)
	}

	if err != nil {
		// The URLs hold the password of a throwaway container, but keep them
		// out of the output anyway.
		hide := strings.NewReplacer(hostURL, "[url]", innerURL, "[url]")

		return fmt.Errorf(
			"testdb: apply %s: %s\n%s",
			SchemaFile,
			hide.Replace(err.Error()),
			hide.Replace(string(out)),
		)
	}

	return nil
}

// Query runs SQL with psql in the container and returns its output as
// unaligned rows, such as "1" for "select 1".
func (db *DB) Query(ctx context.Context, sql string) (string, error) {
	return docker(ctx, "exec", db.id, "psql", "-U", "postgres", "-d", database, "-tAc", sql)
}

// Stop removes the container. It is safe to call more than once.
func (db *DB) Stop() {
	if db == nil || db.id == "" {
		return
	}

	_, _ = docker(context.Background(), "rm", "-f", db.id)
	db.id = ""
}

// Main runs the tests of m with a test database in o.Env, and returns the
// exit code for os.Exit. If o.Env is already set, it uses that database.
// Without Docker it runs the tests without the variable, so they skip, but
// in CI (CI is set) a missing Docker fails the run.
func Main(m *testing.M, o Options) int {
	if o.Env == "" {
		fmt.Fprintln(os.Stderr, "testdb: no Env name")

		return 1
	}

	if os.Getenv(o.Env) != "" {
		return m.Run()
	}

	db, err := Start(context.Background(), o)
	if err != nil {
		if os.Getenv("CI") != "" {
			fmt.Fprintln(os.Stderr, err)

			return 1
		}

		fmt.Fprintf(os.Stderr, "testdb: %v\ntestdb: the database tests skip\n", err)

		return m.Run()
	}

	defer db.Stop()

	if err := os.Setenv(o.Env, db.URL); err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}

	return m.Run()
}

func docker(ctx context.Context, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}

	return strings.TrimSpace(stdout.String()), nil
}

func password() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}

	return hex.EncodeToString(b), nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}

	return b
}
