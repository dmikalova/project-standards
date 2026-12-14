package testdb_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dmikalova/project-standards/testdb"
)

const schema = `schema "demo" {}

table "notes" {
  schema = schema.demo
  column "id" {
    type = integer
    null = false
  }
  primary_key {
    columns = [column.id]
  }
}
`

// TestStart starts a database with a small schema, checks that the table
// is there, and stops it. It needs Docker, so it skips without it, except
// in CI.
func TestStart(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil && os.Getenv("CI") == "" {
		t.Skip("no Docker")
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "db"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(root, testdb.SchemaFile),
		[]byte(schema),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	db, err := testdb.Start(context.Background(), testdb.Options{Schema: "demo", Root: root})
	if err != nil {
		if os.Getenv("CI") == "" && strings.Contains(err.Error(), "is Docker running") {
			t.Skip(err)
		}

		t.Fatal(err)
	}

	t.Cleanup(db.Stop)

	if !strings.Contains(db.URL, "search_path=demo") ||
		!strings.HasPrefix(db.URL, "postgres://postgres:") {
		t.Errorf("URL has no schema: %s", strings.SplitN(db.URL, "@", 2)[1])
	}

	got, err := db.Query(
		context.Background(),
		"select count(*) from information_schema.tables where table_schema = 'demo' and table_name = 'notes'",
	)
	if err != nil || got != "1" {
		t.Errorf("the schema is not applied: %q, %v", got, err)
	}
}
