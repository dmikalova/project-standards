// Package dbguard finds the destructive changes in a planned PostgreSQL schema
// migration, the SQL that `atlas schema diff` prints.
//
// A plan is destructive when it drops a table, a schema or a column, or when
// it drops a constraint or an index that it does not add again with the same
// name. A drop and an add of the same name is a replacement, such as a new
// limit in a CHECK constraint, and loses no data.
//
// Column type changes are not found: the plan has the new type only, so a
// narrower type looks the same as a wider one.
package dbguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A Finding is one destructive change in a plan.
type Finding struct {
	// Statement is the 1-based position of the statement in the plan.
	Statement int
	// Change says what the statement drops.
	Change string
}

func (f Finding) String() string {
	return fmt.Sprintf("statement %d: %s", f.Statement, f.Change)
}

// Check returns the destructive changes in a plan, in statement order. It
// fails only when the plan does not tokenize, such as an unterminated string.
func Check(sql string) ([]Finding, error) {
	toks, err := tokenize(sql)
	if err != nil {
		return nil, err
	}
	p := &plan{added: map[key]bool{}}
	for i, stmt := range splitStatements(toks) {
		p.statement(i+1, stmt)
	}
	return p.result(), nil
}

// guarded are the object kinds after DROP that the guard blocks unless a
// parsed statement says otherwise.
var guarded = []string{"TABLE", "COLUMN", "INDEX", "CONSTRAINT", "SCHEMA"}

// A key names an index, or a constraint of a table.
type key struct {
	kind, table, name string
}

// A pendingDrop is a drop of an index or a constraint, which is allowed only
// if the plan adds the same key again.
type pendingDrop struct {
	stmt  int
	key   key
	label string
}

type plan struct {
	findings []Finding
	drops    []pendingDrop
	added    map[key]bool
}

func (p *plan) find(stmt int, format string, args ...any) {
	p.findings = append(p.findings, Finding{Statement: stmt, Change: fmt.Sprintf(format, args...)})
}

func (p *plan) result() []Finding {
	out := p.findings
	for _, d := range p.drops {
		if !p.added[d.key] {
			out = append(
				out,
				Finding{
					Statement: d.stmt,
					Change:    "drops " + d.label + " and does not add it again",
				},
			)
		}
	}
	slices.SortStableFunc(out, func(a, b Finding) int { return a.Statement - b.Statement })
	return out
}

// statement parses the statements whose drops it understands. Any other DROP
// of a guarded kind, in any statement, is a finding, so a form the parser does
// not know is blocked rather than allowed.
func (p *plan) statement(n int, toks []token) {
	handled := map[int]bool{}
	switch {
	case toks[0].is("DROP"):
		p.dropStatement(n, toks, handled)
	case toks[0].is("CREATE"):
		p.createIndex(toks)
	case len(toks) > 1 && toks[0].is("ALTER") && toks[1].is("TABLE"):
		p.alterTable(n, toks, handled)
	}
	for i, t := range toks {
		if !t.is("DROP") || handled[i] || i+1 == len(toks) {
			continue
		}
		next := toks[i+1]
		if next.kind == word && slices.Contains(guarded, strings.ToUpper(next.text)) {
			p.find(n, "has DROP %s in a form the guard does not parse", strings.ToUpper(next.text))
		}
	}
}

// dropStatement parses DROP TABLE, DROP SCHEMA and DROP INDEX.
func (p *plan) dropStatement(n int, toks []token, handled map[int]bool) {
	if len(toks) < 2 {
		return
	}
	kind := strings.ToUpper(toks[1].text)
	if toks[1].kind != word || kind != "TABLE" && kind != "SCHEMA" && kind != "INDEX" {
		return
	}
	handled[0] = true
	rest := skipWords(toks[2:], "CONCURRENTLY")
	rest = skipWords(rest, "IF", "EXISTS")
	names, rest := nameList(rest)
	if kind != "INDEX" {
		for _, name := range names {
			p.find(n, "drops %s %q", strings.ToLower(kind), name)
		}
		return
	}
	if hasWord(rest, "CASCADE") {
		p.find(n, "drops an index with CASCADE, which also drops the objects that use it")
	}
	for _, name := range names {
		p.drops = append(p.drops, pendingDrop{
			stmt:  n,
			key:   key{kind: "index", name: name},
			label: fmt.Sprintf("index %q", name),
		})
	}
}

// createIndex records the name of an index that CREATE [UNIQUE] INDEX adds.
func (p *plan) createIndex(toks []token) {
	rest := skipWords(toks[1:], "UNIQUE")
	if len(rest) == 0 || !rest[0].is("INDEX") {
		return
	}
	rest = skipWords(rest[1:], "CONCURRENTLY")
	rest = skipWords(rest, "IF", "NOT", "EXISTS")
	if len(rest) == 0 || rest[0].is("ON") {
		return
	}
	if name, _ := qualifiedName(rest); name != "" {
		p.added[key{kind: "index", name: name}] = true
	}
}

// alterTable parses the comma-separated actions of ALTER TABLE: DROP COLUMN,
// DROP CONSTRAINT and ADD CONSTRAINT.
func (p *plan) alterTable(n int, toks []token, handled map[int]bool) {
	i := 2 + countWords(toks[2:], "IF", "EXISTS")
	i += countWords(toks[i:], "ONLY")
	table, used := qualifiedName(toks[i:])
	i += used
	if i < len(toks) && toks[i].isPunct('*') {
		i++
	}
	for _, a := range actions(toks, i) {
		act := toks[a[0]:a[1]]
		switch {
		case act[0].is("DROP"):
			handled[a[0]] = true
			p.dropAction(n, table, act)
		case len(act) > 2 && act[0].is("ADD") && act[1].is("CONSTRAINT"):
			p.added[key{kind: "constraint", table: table, name: act[2].name()}] = true
		}
	}
}

// dropAction parses one DROP action of ALTER TABLE. PostgreSQL makes the word
// COLUMN optional, so a DROP of anything but a constraint drops a column.
func (p *plan) dropAction(n int, table string, act []token) {
	rest := act[1:]
	if len(rest) > 0 && rest[0].is("CONSTRAINT") {
		rest = skipWords(rest[1:], "IF", "EXISTS")
		if len(rest) == 0 {
			p.find(n, "drops a constraint of table %q with no name", table)
			return
		}
		if hasWord(rest, "CASCADE") {
			p.find(n, "drops a constraint with CASCADE, which also drops the objects that use it")
		}
		name := rest[0].name()
		p.drops = append(p.drops, pendingDrop{
			stmt:  n,
			key:   key{kind: "constraint", table: table, name: name},
			label: fmt.Sprintf("constraint %q of table %q", name, table),
		})
		return
	}
	rest = skipWords(rest, "COLUMN")
	rest = skipWords(rest, "IF", "EXISTS")
	column := ""
	if len(rest) > 0 {
		column = rest[0].name()
	}
	p.find(n, "drops column %q of table %q", column, table)
}

// actions returns the [start, end) token ranges of the comma-separated
// actions from token i on. Commas inside parentheses do not separate actions.
func actions(toks []token, i int) [][2]int {
	var out [][2]int
	depth, start := 0, i
	for j := i; j < len(toks); j++ {
		switch {
		case toks[j].isPunct('('):
			depth++
		case toks[j].isPunct(')'):
			depth--
		case toks[j].isPunct(',') && depth == 0:
			if j > start {
				out = append(out, [2]int{start, j})
			}
			start = j + 1
		}
	}
	if start < len(toks) {
		out = append(out, [2]int{start, len(toks)})
	}
	return out
}

// nameList reads comma-separated, possibly schema-qualified names and returns
// the last part of each, then the tokens after the list.
func nameList(toks []token) ([]string, []token) {
	var names []string
	for {
		name, used := qualifiedName(toks)
		if used == 0 {
			return names, toks
		}
		names = append(names, name)
		toks = toks[used:]
		if len(toks) == 0 || !toks[0].isPunct(',') {
			return names, toks
		}
		toks = toks[1:]
	}
}

// qualifiedName reads a name such as "schema"."table" and returns its last
// part and the number of tokens it used.
func qualifiedName(toks []token) (string, int) {
	name, i := "", 0
	for i < len(toks) && (toks[i].kind == word || toks[i].kind == ident) {
		name = toks[i].name()
		i++
		if i+1 < len(toks) && toks[i].isPunct('.') {
			i++
			continue
		}
		break
	}
	return name, i
}

// skipWords drops the keyword sequence from the front of toks if it is there.
func skipWords(toks []token, words ...string) []token {
	return toks[countWords(toks, words...):]
}

// countWords returns len(words) if toks starts with those keywords, else 0.
func countWords(toks []token, words ...string) int {
	if len(toks) < len(words) {
		return 0
	}
	for i, w := range words {
		if !toks[i].is(w) {
			return 0
		}
	}
	return len(words)
}

func hasWord(toks []token, w string) bool {
	return slices.ContainsFunc(toks, func(t token) bool { return t.is(w) })
}

type tokenKind int

const (
	word  tokenKind = iota // a keyword or an unquoted identifier
	ident                  // a double-quoted identifier
	str                    // a string literal or a dollar-quoted body
	punct                  // any other single character
)

type token struct {
	kind tokenKind
	// text is the word as written, the unescaped value of an identifier or a
	// string, or the character of a punct.
	text string
}

func (t token) is(keyword string) bool {
	return t.kind == word && strings.EqualFold(t.text, keyword)
}

func (t token) isPunct(c byte) bool {
	return t.kind == punct && t.text == string(c)
}

// name returns the identifier as PostgreSQL resolves it: a quoted identifier
// keeps its case and an unquoted one folds to lower case.
func (t token) name() string {
	if t.kind == ident {
		return t.text
	}
	return strings.ToLower(t.text)
}

// splitStatements splits the tokens at each semicolon and drops empty
// statements.
func splitStatements(toks []token) [][]token {
	var out [][]token
	start := 0
	for i, t := range toks {
		if t.isPunct(';') {
			if i > start {
				out = append(out, toks[start:i])
			}
			start = i + 1
		}
	}
	if start < len(toks) {
		out = append(out, toks[start:])
	}
	return out
}

// tokenize splits SQL into tokens and skips white space and comments.
func tokenize(sql string) ([]token, error) {
	var toks []token
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case strings.IndexByte(" \t\n\r\f", c) >= 0:
			i++
		case strings.HasPrefix(sql[i:], "--"):
			end := strings.IndexByte(sql[i:], '\n')
			if end < 0 {
				return toks, nil
			}
			i += end + 1
		case strings.HasPrefix(sql[i:], "/*"):
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return nil, errors.New("dbguard: unterminated comment")
			}
			i += end + 4
		case c == '\'' || c == '"':
			text, n, err := quoted(sql[i:])
			if err != nil {
				return nil, err
			}
			kind := str
			if c == '"' {
				kind = ident
			}
			toks = append(toks, token{kind: kind, text: text})
			i += n
		case c == '$' && dollarTag(sql[i:]) != "":
			tag := dollarTag(sql[i:])
			end := strings.Index(sql[i+len(tag):], tag)
			if end < 0 {
				return nil, fmt.Errorf("dbguard: unterminated %s quote", tag)
			}
			toks = append(toks, token{kind: str, text: sql[i+len(tag) : i+len(tag)+end]})
			i += 2*len(tag) + end
		case isWordByte(c) && (c < '0' || c > '9'):
			j := i + 1
			for j < len(sql) && (isWordByte(sql[j]) || sql[j] == '$') {
				j++
			}
			toks = append(toks, token{kind: word, text: sql[i:j]})
			i = j
		default:
			toks = append(toks, token{kind: punct, text: sql[i : i+1]})
			i++
		}
	}
	return toks, nil
}

// quoted reads a string or an identifier that starts with its quote character
// and returns its value and its length. A doubled quote is one quote.
func quoted(s string) (string, int, error) {
	q := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] != q {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == q {
			b.WriteByte(q)
			i++
			continue
		}
		return b.String(), i + 1, nil
	}
	return "", 0, fmt.Errorf("dbguard: unterminated %c quote", q)
}

// dollarTag returns the opening tag of a dollar quote, such as $$ or $body$,
// or "" if s does not start with one. A tag does not start with a digit, so
// $1 is a parameter.
func dollarTag(s string) string {
	for i := 1; i < len(s); i++ {
		switch {
		case s[i] == '$':
			return s[:i+1]
		case !isWordByte(s[i]) || i == 1 && s[i] >= '0' && s[i] <= '9':
			return ""
		}
	}
	return ""
}

func isWordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c >= 0x80
}

// CheckFile fails if the plan in file has destructive changes. The error
// lists them, one on each line.
func CheckFile(file string) error {
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return err
	}
	findings, err := Check(string(data))
	if err != nil || len(findings) == 0 {
		return err
	}
	lines := make([]string, len(findings))
	for i, f := range findings {
		lines[i] = "  " + f.String()
	}
	return fmt.Errorf("destructive changes in %s:\n%s", file, strings.Join(lines, "\n"))
}
