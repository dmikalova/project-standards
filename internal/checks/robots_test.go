package checks

import (
	"os"
	"strings"
	"testing"
)

func TestRobots(t *testing.T) {
	newRepo(t)
	writeFiles(t, map[string]string{
		// A public policy and an app policy block the queries.
		"site/public/robots.txt": "User-agent: GPTBot\nDisallow: /\n\n" +
			"User-agent: *\nDisallow: /*?  # search pages\nDisallow: /api/\n",
		"app/robots.txt": "User-agent: *\nDisallow: /\n",
		// Only the AI group blocks everything; the * group allows queries.
		"codex/robots.txt": "User-agent: ClaudeBot\nDisallow: /\n\nUser-agent: *\nDisallow: /manage\n",
		"bare/robots.txt":  "User-agent: Bingbot\nDisallow: /*?\n",
		"server/codex.go": "package server\n\n// Serve User-agent: lines with mklv-ui robots.\n" +
			"func robots() string { return \"User-agent: *\\nDisallow: /manage\\n\" }\n",
		"server/raw.go":         "package server\n\nconst policy = `\nUser-agent: *\nDisallow: /\n`\n",
		"server/robots_test.go": "package server\n\nconst want = \"User-agent: *\\n\"\n",
		"server/page_templ.go":  "package server\n\nconst x = \"User-agent: *\"\n",
	})
	var err error
	out := captureStdout(t, func() { err = testChecks.Robots() })
	if out != "" {
		t.Errorf("output = %q, want none on failure", out)
	}
	wantErr(t, err, "crawler policy problems; serve the shared policy of mklv-ui robots")
	got := err.Error()[strings.Index(err.Error(), "\n")+1:]
	want := "  bare/robots.txt: the User-agent: * group does not block a URL with a query\n" +
		"  codex/robots.txt: the User-agent: * group does not block a URL with a query\n" +
		"  server/codex.go:4: a crawler policy written in Go\n" +
		"  server/raw.go:4: a crawler policy written in Go"
	if got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestRobotsClean(t *testing.T) {
	newRepo(t)
	writeFiles(t, map[string]string{
		"main.go": "package main\n\n// Header User-Agent is not a policy.\nvar h = \"User-Agent\"\n" +
			"var msg = \"the User-agent: * group\"\n",
		"public/robots.txt": "User-agent: *\nDisallow: /*?\n",
	})
	var err error
	out := captureStdout(t, func() { err = testChecks.Robots() })
	if err != nil || out != "test robots: checked 2 files\n" {
		t.Errorf("err = %v, output %q", err, out)
	}
}

func TestBlocksQueriesGroups(t *testing.T) {
	cases := map[string]bool{
		"User-agent: *\nDisallow: /*?\n":                           true,
		"User-agent: a\nUser-agent: *\nDisallow: /\n":              true,
		"User-agent: *\nAllow: /x\nUser-agent: a\nDisallow: /*?\n": false,
		"user-agent: *\ndisallow: /*?\n":                           true,
		"User-agent: *\nDisallow: /api/\n":                         false,
		"":                                                         false,
	}
	for text, want := range cases {
		if got := blocksQueries(text); got != want {
			t.Errorf("blocksQueries(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestRobotsErrors(t *testing.T) {
	t.Run("not a git repository", func(t *testing.T) {
		t.Chdir(t.TempDir())
		wantErr(t, testChecks.Robots(), "git ls-files")
	})
	t.Run("unreadable file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads any file")
		}
		newRepo(t)
		writeFiles(t, map[string]string{"robots.txt": "User-agent: *\nDisallow: /\n"})
		if err := os.Chmod("robots.txt", 0o000); err != nil {
			t.Fatal(err)
		}
		wantErr(t, testChecks.Robots(), "robots.txt")
	})
}
