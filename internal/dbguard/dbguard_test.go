package dbguard

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCheck(t *testing.T) {
	tests := []struct {
		name string
		sql  string
		want []string
	}{
		{
			name: "check replaced",
			sql: `-- Modify "notes" table
ALTER TABLE "keyforge_decks"."notes" DROP CONSTRAINT "notes_body_length",
  ADD CONSTRAINT "notes_body_length" CHECK (char_length(body) <= 5000);`,
		},
		{
			name: "check replaced in two statements",
			sql: `ALTER TABLE "s"."notes" DROP CONSTRAINT "notes_body_length";
ALTER TABLE "s"."notes" ADD CONSTRAINT "notes_body_length" CHECK (char_length(body) <= 5000);`,
		},
		{
			name: "index replaced",
			sql: `-- Drop index "decks_name_idx" from table: "decks"
DROP INDEX "s"."decks_name_idx";
-- Create index "decks_name_idx" to table: "decks"
CREATE INDEX "decks_name_idx" ON "s"."decks" ("name", "id");`,
		},
		{
			name: "unique index replaced concurrently",
			sql: `DROP INDEX CONCURRENTLY IF EXISTS s.decks_key;
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS decks_key ON s.decks (key);`,
		},
		{
			name: "constraint dropped only",
			sql:  `ALTER TABLE "s"."notes" DROP CONSTRAINT "notes_body_length";`,
			want: []string{
				`statement 1: drops constraint "notes_body_length" of table "notes" and does not add it again`,
			},
		},
		{
			name: "constraint re-added on another table",
			sql: `ALTER TABLE "s"."notes" DROP CONSTRAINT "len";
ALTER TABLE "s"."tags" ADD CONSTRAINT "len" CHECK (true);`,
			want: []string{
				`statement 1: drops constraint "len" of table "notes" and does not add it again`,
			},
		},
		{
			name: "constraint dropped with cascade",
			sql: `ALTER TABLE s.notes DROP CONSTRAINT IF EXISTS c CASCADE,
  ADD CONSTRAINT c CHECK (true);`,
			want: []string{
				"statement 1: drops a constraint with CASCADE, which also drops the objects that use it",
			},
		},
		{
			name: "constraint drop with no name",
			sql:  `ALTER TABLE s.notes DROP CONSTRAINT`,
			want: []string{`statement 1: drops a constraint of table "notes" with no name`},
		},
		{
			name: "index dropped only",
			sql:  `DROP INDEX "s"."decks_name_idx";`,
			want: []string{`statement 1: drops index "decks_name_idx" and does not add it again`},
		},
		{
			name: "index dropped with cascade",
			sql:  `DROP INDEX a CASCADE; CREATE INDEX a ON t (x);`,
			want: []string{
				"statement 1: drops an index with CASCADE, which also drops the objects that use it",
			},
		},
		{
			name: "two indexes dropped, one added",
			sql:  `DROP INDEX a, s.b; CREATE INDEX b ON t (x); CREATE INDEX ON t (y);`,
			want: []string{`statement 1: drops index "a" and does not add it again`},
		},
		{
			name: "index list with a trailing comma",
			sql:  `DROP INDEX a,`,
			want: []string{`statement 1: drops index "a" and does not add it again`},
		},
		{
			name: "column dropped",
			sql:  `ALTER TABLE "s"."decks" DROP COLUMN "notes";`,
			want: []string{`statement 1: drops column "notes" of table "decks"`},
		},
		{
			name: "column dropped without the COLUMN word",
			sql:  `alter table if exists only s.decks * drop if exists Notes;`,
			want: []string{`statement 1: drops column "notes" of table "decks"`},
		},
		{
			name: "column dropped beside a replaced check",
			sql: `ALTER TABLE s.notes DROP CONSTRAINT c, ADD CONSTRAINT c CHECK (f(a, b)),
  DROP COLUMN old;`,
			want: []string{`statement 1: drops column "old" of table "notes"`},
		},
		{
			name: "column drop with no name",
			sql:  `ALTER TABLE t DROP`,
			want: []string{`statement 1: drops column "" of table "t"`},
		},
		{
			name: "table dropped",
			sql:  `-- Drop "old" table` + "\n" + `DROP TABLE "s"."old";`,
			want: []string{`statement 1: drops table "old"`},
		},
		{
			name: "tables dropped if they exist",
			sql:  `drop table if exists a, "B" cascade`,
			want: []string{`statement 1: drops table "a"`, `statement 1: drops table "B"`},
		},
		{
			name: "schema dropped",
			sql:  `DROP SCHEMA "s" CASCADE;`,
			want: []string{`statement 1: drops schema "s"`},
		},
		{
			name: "lower case replacement",
			sql: `alter table s.notes drop constraint notes_body_length,
  add constraint notes_body_length check (char_length(body) <= 5000);`,
		},
		{
			name: "unquoted drop matches quoted lower case add",
			sql: `ALTER TABLE s.notes DROP CONSTRAINT NOTES_BODY_LENGTH;
ALTER TABLE "s"."NOTES" ADD CONSTRAINT "notes_body_length" CHECK (true);`,
			want: []string{
				`statement 1: drops constraint "notes_body_length" of table "notes" and does not add it again`,
			},
		},
		{
			name: "quoted names keep their case",
			sql: `ALTER TABLE s.notes DROP CONSTRAINT "Len";
ALTER TABLE s.notes ADD CONSTRAINT len CHECK (true);
DROP INDEX "Idx"; CREATE INDEX idx ON t (x);`,
			want: []string{
				`statement 1: drops constraint "Len" of table "notes" and does not add it again`,
				`statement 3: drops index "Idx" and does not add it again`,
			},
		},
		{
			name: "escaped quotes in names",
			sql:  `ALTER TABLE t DROP CONSTRAINT "a""b", ADD CONSTRAINT "a""b" CHECK (x <> 'it''s');`,
		},
		{
			name: "drop words in strings and comments",
			sql: `/* DROP TABLE x */ -- DROP COLUMN y
ALTER TABLE t ADD CONSTRAINT c CHECK (body <> 'DROP TABLE t');
COMMENT ON TABLE t IS $body$ DROP SCHEMA s $body$;
SELECT $$DROP INDEX i$$, $1;`,
		},
		{
			name: "column changes that drop no data",
			sql: `ALTER TABLE t ALTER COLUMN c DROP DEFAULT, ALTER c DROP NOT NULL,
  ALTER COLUMN d TYPE bigint, ADD COLUMN e text, ADD CHECK (e <> '');`,
		},
		{
			name: "drop of an unguarded kind",
			sql:  `DROP VIEW v; DROP FUNCTION f(); DROP TYPE "mood";`,
		},
		{
			name: "drop in a form the guard does not parse",
			sql:  `ALTER DOMAIN d DROP CONSTRAINT c; CREATE TABLE t (a int); DROP;`,
			want: []string{"statement 1: has DROP CONSTRAINT in a form the guard does not parse"},
		},
		{
			name: "empty plan",
			sql:  "-- no changes\n;;",
		},
		{
			name: "comment at the end with no newline",
			sql:  "ALTER TABLE t ADD COLUMN c int; -- done",
		},
		{
			name: "create of something that is not an index",
			sql:  `CREATE UNIQUE; CREATE INDEX; CREATE INDEX IF NOT EXISTS ON t (x); CREATE INDEX ();`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			findings, err := Check(tt.sql)
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			var got []string
			for _, f := range findings {
				got = append(got, f.String())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("findings\n got: %q\nwant: %q", got, tt.want)
			}
		})
	}
}

func TestCheckErrors(t *testing.T) {
	for _, sql := range []string{
		`ALTER TABLE t ADD CONSTRAINT c CHECK (x <> 'open`,
		`ALTER TABLE "t`,
		`/* open comment`,
		`SELECT $tag$ open`,
	} {
		if _, err := Check(sql); err == nil {
			t.Errorf("Check(%q) = nil error, want one", sql)
		}
	}
}

func TestDollarTag(t *testing.T) {
	for s, want := range map[string]string{
		"$$x":     "$$",
		"$body$x": "$body$",
		"$1":      "",
		"$a b$":   "",
		"$abc":    "",
	} {
		if got := dollarTag(s); got != want {
			t.Errorf("dollarTag(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestCheckFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, sql string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(sql), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := CheckFile(
		write("ok.sql", "ALTER TABLE t DROP CONSTRAINT c, ADD CONSTRAINT c CHECK (true);"),
	); err != nil {
		t.Errorf("replacement: %v", err)
	}
	bad := write("bad.sql", "DROP TABLE a; ALTER TABLE b DROP COLUMN c;")
	want := "destructive changes in " + bad + ":\n" +
		`  statement 1: drops table "a"` + "\n" +
		`  statement 2: drops column "c" of table "b"`
	if err := CheckFile(bad); err == nil || err.Error() != want {
		t.Errorf("drops: got %v, want %q", err, want)
	}
	if err := CheckFile(write("open.sql", "'")); err == nil {
		t.Error("unterminated string: no error")
	}
	if err := CheckFile(filepath.Join(dir, "missing.sql")); err == nil {
		t.Error("missing file: no error")
	}
}
