package checks

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"strings"
)

// robotsHelp says how to fix a policy that the robots check reports.
const robotsHelp = "serve the shared policy of mklv-ui robots (robots.Handler, with " +
	"robots.Extra for the lines of the site), or block every URL with a query in the " +
	"User-agent: * group (Disallow: /*?, or Disallow: / for an app)"

// Robots fails if a crawler policy lets crawlers fetch the URLs with a query,
// or if Go code writes a crawler policy of its own.
//
// A search or a filter page answers each query, so a crawler that follows the
// queries makes thousands of requests. The shared policy of mklv-ui robots
// blocks them and the AI crawlers, so Go code serves that policy and adds its
// own lines with robots.Extra. A robots.txt file must block the queries in its
// User-agent: * group.
func (c *Checks) Robots() error {
	files, err := ProjectFiles(nil)
	if err != nil {
		return err
	}
	var found []string
	checked := 0
	for _, f := range files {
		robotsFile := path.Base(f) == "robots.txt"
		goSource := path.Ext(f) == ".go" && pageSource(f)
		if !robotsFile && !goSource {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		checked++
		if robotsFile && !blocksQueries(string(data)) {
			found = append(found, f+": the User-agent: * group does not block a URL with a query")
		}
		if goSource {
			found = append(found, policyLiterals(f, string(data))...)
		}
	}
	if len(found) > 0 {
		return fmt.Errorf(
			"crawler policy problems; %s:\n  %s",
			robotsHelp,
			strings.Join(found, "\n  "),
		)
	}
	fmt.Printf("%s: checked %d files\n", c.label("robots"), checked)
	return nil
}

// blocksQueries reports whether the User-agent: * group of a robots.txt
// disallows every URL with a query: Disallow: /*? or Disallow: /.
func blocksQueries(text string) bool {
	star, inRules := false, false
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "user-agent":
			// A User-agent line after the rules of a group starts a new group.
			if inRules {
				star, inRules = false, false
			}
			star = star || value == "*"
		default:
			inRules = true
			if star && key == "disallow" && (value == "/" || value == "/*?") {
				return true
			}
		}
	}
	return false
}

// policyLine matches a robots.txt line in a Go string: a User-agent line
// that ends with an escaped newline, such as "User-agent: *\n".
var policyLine = regexp.MustCompile(`User-agent:[^"\\]*\\n`)

// policyLiterals returns "file:line" for each line of Go code, not a
// comment, that writes a robots.txt line: a User-agent line in a string, or
// a line of a raw string that starts with one.
func policyLiterals(name, text string) []string {
	var hits []string
	n := 0
	for line := range strings.Lines(text) {
		n++
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "//") {
			continue
		}
		if policyLine.MatchString(code) || strings.HasPrefix(code, "User-agent:") {
			hits = append(hits, fmt.Sprintf("%s:%d: a crawler policy written in Go", name, n))
		}
	}
	return hits
}
