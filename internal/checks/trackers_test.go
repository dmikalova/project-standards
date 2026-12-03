package checks

import (
	"os"
	"strings"
	"testing"
)

func TestTrackers(t *testing.T) {
	newRepo(t)
	writeFiles(t, map[string]string{
		"mklv.config.json": `{"tools":{"trackers":{"exclude":["vendor/**"]}}}`,
		"web/index.html": "<html>\n" +
			`<script src="https://www.googletagmanager.com/gtag/js?id=G-1"></script>` + "\n",
		"web/page.templ":     `<link href="https://fonts.googleapis.com/css2?family=X">` + "\n",
		"web/page_templ.go":  `"https://fonts.googleapis.com/css2?family=X"` + "\n",
		"web/page_test.go":   `"https://www.google-analytics.com/g/collect"` + "\n",
		"web/style.CSS":      "a {}\n@import url(//FONTS.GSTATIC.COM/s/x.woff2);\n",
		"web/icon.svg":       "\x00<svg><image href=\"https://connect.facebook.net/x\"/></svg>",
		"web/near.js":        "xhotjar.com hotjar.community clarity.ms.example.org youtube.com/embedded\n",
		"web/end.js":         "// see clarity.ms.\nload('https://accounts.google.com/gsi/client');\n",
		"web/empty.js":       "",
		"docs/notes.md":      "We do not use hotjar.com.\n",
		"config/hosts.yaml":  "- doubleclick.net\n",
		"vendor/tracking.js": "connect.facebook.net\n",
	})
	var err error
	out := captureStdout(t, func() { err = testChecks.Trackers() })
	if out != "" {
		t.Errorf("output = %q, want none on failure", out)
	}
	wantErr(t, err, "third-party tracker hosts found; self-host the resource or remove it")
	got := err.Error()[strings.Index(err.Error(), "\n")+1:]
	want := "  web/end.js:1: clarity.ms\n" +
		"  web/end.js:2: accounts.google.com/gsi\n" +
		"  web/index.html:2: googletagmanager.com\n" +
		"  web/page.templ:1: fonts.googleapis.com\n" +
		"  web/style.CSS:2: fonts.gstatic.com"
	if got != want {
		t.Errorf("findings =\n%s\nwant\n%s", got, want)
	}
}

func TestTrackersClean(t *testing.T) {
	newRepo(t)
	writeFiles(t, map[string]string{
		"main.go":     "package main\n",
		"web/app.js":  "fetch('/api');\n",
		"README.md":   "No googletagmanager.com here.\n",
		"web/app.css": "body {}\n",
	})
	var err error
	out := captureStdout(t, func() { err = testChecks.Trackers() })
	if err != nil || out != "test trackers: checked 3 files\n" {
		t.Errorf("err = %v, output %q", err, out)
	}
}

func TestTrackersSkip(t *testing.T) {
	newRepo(t)
	writeFiles(t, map[string]string{
		"mklv.config.json": `{"tools":{"trackers":{"skip":true}}}`,
		"index.html":       "https://www.googletagmanager.com/gtag/js\n",
	})
	var err error
	out := captureStdout(t, func() { err = testChecks.Trackers() })
	if err != nil || out != "test trackers: skipped: tools.trackers.skip is set\n" {
		t.Errorf("err = %v, output %q", err, out)
	}
}

func TestTrackersErrors(t *testing.T) {
	t.Run("bad config", func(t *testing.T) {
		newRepo(t)
		writeFiles(t, map[string]string{"mklv.config.json": "{"})
		wantErr(t, testChecks.Trackers(), "mklv.config.json")
	})
	t.Run("bad settings", func(t *testing.T) {
		newRepo(t)
		writeFiles(t, map[string]string{"mklv.config.json": `{"tools":{"trackers":{"x":1}}}`})
		wantErr(t, testChecks.Trackers(), `tools.trackers: json: unknown field "x"`)
	})
	t.Run("not a git repository", func(t *testing.T) {
		t.Chdir(t.TempDir())
		wantErr(t, testChecks.Trackers(), "git ls-files")
	})
	t.Run("unreadable file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads any file")
		}
		newRepo(t)
		writeFiles(t, map[string]string{"app.js": "x\n"})
		if err := os.Chmod("app.js", 0o000); err != nil {
			t.Fatal(err)
		}
		wantErr(t, testChecks.Trackers(), "app.js")
	})
}
