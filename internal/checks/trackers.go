package checks

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/dmikalova/project-standards/internal/config"
	"github.com/dmikalova/project-standards/internal/generate"
)

// pageExts are the file types that a site serves or builds its pages from.
// The trackers check reads only these. Prose and config, such as Markdown,
// YAML and JSON, can name a tracker host to discuss it or to block it, and a
// browser never loads them as a page.
var pageExts = map[string]bool{
	".astro": true, ".cjs": true, ".css": true, ".go": true, ".gohtml": true,
	".htm": true, ".html": true, ".js": true, ".jsx": true, ".less": true,
	".mjs": true, ".mts": true, ".sass": true, ".scss": true, ".svelte": true,
	".svg": true, ".templ": true, ".tmpl": true, ".ts": true, ".tsx": true,
	".vue": true,
}

// pageSource reports whether the trackers check reads a file. Go tests are
// not served. templ writes each *_templ.go from a .templ file, and the check
// reports the .templ file.
func pageSource(name string) bool {
	if strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_templ.go") {
		return false
	}
	return pageExts[strings.ToLower(path.Ext(name))]
}

// Trackers fails if a page source names a third-party tracker host.
//
// It enforces the cookie and privacy standard (ADR 0012): a site loads no
// third-party resource that sets cookies or tracks. It reads the project's
// files of the types a site serves or builds its pages from, skips binary
// files, and reports each match as file:line and the host. The hosts and the
// excluded paths come from tools.trackers in mklv.config.json, and
// tools.trackers.skip turns the check off for a project that serves no page.
func (c *Checks) Trackers() error {
	p, err := config.Load(".")
	if err != nil {
		return err
	}
	s, err := generate.TrackerSettings(p)
	if err != nil {
		return err
	}
	if s.Skip {
		fmt.Printf("%s: skipped: tools.trackers.skip is set\n", c.label("trackers"))
		return nil
	}
	files, err := ProjectFiles(s.Exclude)
	if err != nil {
		return err
	}
	hosts := make([]string, len(s.Hosts))
	for i, h := range s.Hosts {
		hosts[i] = strings.ToLower(h)
	}
	var found []string
	checked := 0
	for _, f := range files {
		if !pageSource(f) {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if binary(data) {
			continue
		}
		checked++
		found = append(found, trackerHits(f, data, hosts)...)
	}
	if len(found) > 0 {
		return fmt.Errorf("third-party tracker hosts found; self-host the resource or remove it "+
			"(see docs/standards/cookies-and-privacy.md in project-standards):\n  %s",
			strings.Join(found, "\n  "))
	}
	fmt.Printf("%s: checked %d files\n", c.label("trackers"), checked)
	return nil
}

// binary reports whether data looks binary: git's test, a NUL byte in the
// first 8000 bytes.
func binary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}

// trackerHits returns "file:line: host" for each line of data that names one
// of hosts, which must be lower case.
func trackerHits(name string, data []byte, hosts []string) []string {
	var hits []string
	n := 0
	for line := range strings.Lines(string(data)) {
		n++
		line = strings.ToLower(line)
		for _, h := range hosts {
			if namesHost(line, h) {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", name, n, h))
			}
		}
	}
	return hits
}

// namesHost reports whether line names host or a subdomain of it. The match
// must not continue a longer name: "xtracker.example" and
// "tracker.examples" do not name tracker.example, but "cdn.tracker.example"
// does.
func namesHost(line, host string) bool {
	for i := 0; ; {
		j := strings.Index(line[i:], host)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(host)
		before := start == 0 || line[start-1] == '.' || !nameByte(line[start-1])
		after := end == len(line) || !nameByte(line[end]) ||
			line[end] == '.' && (end+1 == len(line) || !nameByte(line[end+1]))
		if before && after {
			return true
		}
		i = start + 1
	}
}

// nameByte reports whether b can be part of a host name or a path segment.
func nameByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-' || b == '.' || b == '_'
}
