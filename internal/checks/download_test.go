package checks

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeScript is a fake tool: it prints its arguments and exits with
// $FAKE_EXIT, or 0.
const fakeScript = "#!/bin/sh\necho \"args: $*\"\nexit ${FAKE_EXIT:-0}\n"

// tarGz builds a .tar.gz. Each entry is a regular file, or a directory when
// its name ends in a slash.
func tarGz(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range entries {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}
		hdr.Typeflag = tar.TypeReg
		if strings.HasSuffix(name, "/") {
			hdr.Typeflag, hdr.Size = tar.TypeDir, 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// gzipped compresses data.
func gzipped(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fakeRelease serves archive from a test server and returns a Binary pinned
// to it for this platform, with the cache in a new temporary directory, and
// the count of downloads.
func fakeRelease(t *testing.T, archive []byte) (Binary, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(archive)
	}))
	t.Cleanup(srv.Close)
	cache := t.TempDir()
	saved := cacheDir
	cacheDir = func() (string, error) { return cache, nil }
	t.Cleanup(func() { cacheDir = saved })
	b := Binary{
		Name:    "tool",
		Version: "1.0.0",
		Assets: map[string]Asset{
			platform: {URL: srv.URL + "/tool.tar.gz", SHA256: sha(archive), Member: "tool-bin"},
		},
	}
	return b, &hits
}

// cachedPath is where install keeps b's tool.
func cachedPath(t *testing.T, b Binary) string {
	t.Helper()
	base, err := cacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(base, "project-standards", "tool-"+b.Assets[platform].SHA256, "tool")
}

func TestDownloadRun(t *testing.T) {
	b, hits := fakeRelease(t, tarGz(t, map[string]string{
		"docs/":    "",
		"README":   "not the tool",
		"tool-bin": fakeScript,
	}))
	var status int
	var err error
	out := captureStdout(t, func() { status, err = DownloadRun(b, "a", "b") })
	if status != 0 || err != nil || out != "args: a b\n" {
		t.Errorf("first run = %d, %v, output %q", status, err, out)
	}
	t.Setenv("FAKE_EXIT", "3")
	out = captureStdout(t, func() { status, err = DownloadRun(b, "c") })
	if status != 3 || err == nil || out != "args: c\n" {
		t.Errorf("failing run = %d, %v, output %q", status, err, out)
	}
	if hits.Load() != 1 {
		t.Errorf("downloaded %d times, want once and then the cache", hits.Load())
	}
}

func TestDownloadRunNotExecutable(t *testing.T) {
	b, _ := fakeRelease(t, tarGz(t, map[string]string{"tool-bin": fakeScript}))
	// A cached file that is not a program fails to start.
	writeFiles(t, map[string]string{cachedPath(t, b): "not a program"})
	status, err := DownloadRun(b)
	if status != -1 {
		t.Errorf("status = %d, want -1", status)
	}
	wantErr(t, err, "tool: ")
}

func TestDownloadRunUnsupportedPlatform(t *testing.T) {
	b, _ := fakeRelease(t, tarGz(t, map[string]string{"tool-bin": fakeScript}))
	b.Assets["linux/s390x"] = Asset{}
	saved := platform
	platform = "plan9/386"
	t.Cleanup(func() { platform = saved })
	status, err := DownloadRun(b)
	if status != -1 {
		t.Errorf("status = %d, want -1", status)
	}
	wantErr(t, err, "tool 1.0.0 has no pinned build for plan9/386; the pinned builds are ")
	wantErr(t, err, "linux/s390x")
	wantErr(t, err, saved)
}

func TestDownloadRunNoCacheDir(t *testing.T) {
	b, _ := fakeRelease(t, tarGz(t, map[string]string{"tool-bin": fakeScript}))
	cacheDir = func() (string, error) { return "", errors.New("no home") }
	_, err := DownloadRun(b)
	wantErr(t, err, "tool: finding the user cache directory: no home")
}

func TestDownloadRunChecksumMismatch(t *testing.T) {
	b, _ := fakeRelease(t, tarGz(t, map[string]string{"tool-bin": fakeScript}))
	asset := b.Assets[platform]
	asset.SHA256 = strings.Repeat("0", 64)
	b.Assets[platform] = asset
	_, err := DownloadRun(b)
	wantErr(t, err, "tool: checksum mismatch for "+asset.URL+": got sha256 ")
	wantErr(t, err, "want "+asset.SHA256)
	if _, err := os.Stat(cachedPath(t, b)); err == nil {
		t.Error("a download with a bad checksum was cached")
	}
}

func TestDownloadRunBadArchive(t *testing.T) {
	tests := []struct {
		name    string
		archive []byte
		want    string
	}{
		{"not gzip", []byte("plain text, not a gzip stream"), "gzip: invalid header"},
		{"not tar", gzipped(t, []byte("x")), "unexpected EOF"},
		{
			"no member",
			tarGz(t, map[string]string{"other": "x"}),
			"the archive holds no file tool-bin",
		},
		{"truncated member", truncatedTar(t), "unexpected EOF"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, _ := fakeRelease(t, tt.archive)
			_, err := DownloadRun(b)
			wantErr(t, err, "tool: "+b.Assets[platform].URL+": "+tt.want)
		})
	}
}

// truncatedTar is a .tar.gz whose tool-bin entry stops short of its size.
func truncatedTar(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	content := strings.Repeat("x", 4096)
	if err := tw.WriteHeader(&tar.Header{
		Name: "tool-bin", Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, content); err != nil {
		t.Fatal(err)
	}
	return gzipped(t, buf.Bytes()[:1024])
}

func TestDownloadRunHTTPErrors(t *testing.T) {
	b, _ := fakeRelease(t, nil)
	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{
			"not found",
			func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) },
			"404 Not Found",
		},
		{
			"short body",
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", "100")
				_, _ = io.WriteString(w, "short")
			},
			"unexpected EOF",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()
			b.Assets[platform] = Asset{URL: srv.URL + "/x.tar.gz", SHA256: "x", Member: "tool-bin"}
			_, err := DownloadRun(b)
			wantErr(t, err, "tool: downloading "+srv.URL+"/x.tar.gz: "+tt.want)
		})
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	b.Assets[platform] = Asset{URL: srv.URL + "/x.tar.gz", SHA256: "x", Member: "tool-bin"}
	_, err := DownloadRun(b)
	wantErr(t, err, "connect")
}

func TestDownloadRunCacheErrors(t *testing.T) {
	archive := tarGz(t, map[string]string{"tool-bin": fakeScript})

	t.Run("cache is a file", func(t *testing.T) {
		b, _ := fakeRelease(t, archive)
		base, _ := cacheDir()
		writeFiles(t, map[string]string{filepath.Join(base, "project-standards"): "a file"})
		_, err := DownloadRun(b)
		wantErr(t, err, "tool: caching the tool: ")
	})
	t.Run("temporary file is a directory", func(t *testing.T) {
		b, _ := fakeRelease(t, archive)
		tmp := cachedPath(t, b) + "." + strconv.Itoa(os.Getpid()) + ".tmp"
		if err := os.MkdirAll(tmp, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := DownloadRun(b)
		wantErr(t, err, "tool: caching the tool: ")
	})
	t.Run("tool path is a directory", func(t *testing.T) {
		b, _ := fakeRelease(t, archive)
		writeFiles(t, map[string]string{filepath.Join(cachedPath(t, b), "x"): "x"})
		_, err := DownloadRun(b)
		wantErr(t, err, "tool: caching the tool: ")
		left, _ := filepath.Glob(cachedPath(t, b) + ".*.tmp")
		if len(left) > 0 {
			t.Errorf("left temporary files: %v", left)
		}
	})
}
