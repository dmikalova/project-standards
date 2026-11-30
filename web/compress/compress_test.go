package compress

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

// page is a body large enough to compress.
var page = strings.Repeat("<p>Troll heals 3 damage.</p>\n", 200)

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func get(target, accept string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if accept != "" {
		r.Header.Set("Accept-Encoding", accept)
	}

	return r
}

func decode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()

	var rd io.Reader

	switch w.Header().Get("Content-Encoding") {
	case "br":
		rd = brotli.NewReader(w.Body)
	case "gzip":
		zr, err := gzip.NewReader(w.Body)
		if err != nil {
			t.Fatal(err)
		}

		rd = zr
	default:
		rd = w.Body
	}

	b, err := io.ReadAll(rd)
	if err != nil {
		t.Fatal(err)
	}

	return string(b)
}

func html(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "99999")
		w.Header().Set("ETag", `"abc"`)
		_, _ = io.WriteString(w, body)
	})
}

func TestNegotiate(t *testing.T) {
	for _, c := range []struct{ accept, want string }{
		{"gzip, deflate, br, zstd", "br"},
		{"gzip", "gzip"},
		{"*", "br"},
		{"br;q=0, gzip;q=0.5", "gzip"},
		{"br;q=x", ""},
		{"br;level=1", "br"},
		{"identity", ""},
		{"", ""},
	} {
		if got := negotiate(c.accept); got != c.want {
			t.Errorf("negotiate(%q) = %q, want %q", c.accept, got, c.want)
		}
	}
}

func TestCompressible(t *testing.T) {
	for _, c := range []struct {
		t    string
		want bool
	}{
		{"text/html; charset=utf-8", true},
		{"text/event-stream", true},
		{"application/json", true},
		{"image/svg+xml", true},
		{"text/javascript", true},
		{"application/wasm", true},
		{"image/png", false},
		{"font/woff2", false},
		{"", false},
	} {
		if got := compressible(c.t); got != c.want {
			t.Errorf("compressible(%q) = %v", c.t, got)
		}
	}
}

func TestLive(t *testing.T) {
	h := Wrap(html(page), Default)

	for _, enc := range []string{"br", "gzip"} {
		w := serve(h, get("/", enc))
		if w.Header().Get("Content-Encoding") != enc || w.Header().Get("Content-Length") != "" ||
			w.Header().Get("ETag") != `W/"abc"` || w.Header().Get("Vary") != "Accept-Encoding" {
			t.Errorf("%s headers: %v", enc, w.Header())
		}

		if got := decode(t, w); got != page {
			t.Errorf("%s body: %d bytes", enc, len(got))
		}

		if w.Body.Len() >= len(page) {
			t.Errorf("%s did not shrink", enc)
		}
	}

	// The pooled writers are reused.
	if got := decode(t, serve(h, get("/", "br"))); got != page {
		t.Error("second br body differs")
	}
}

func TestPlain(t *testing.T) {
	cases := map[string]struct {
		h      http.Handler
		r      *http.Request
		status int
	}{
		"no accept": {html(page), get("/", ""), 200},
		"head":      {html(page), httptest.NewRequest(http.MethodHead, "/", nil), 200},
		"small":     {html("<p>hi</p>"), get("/", "br"), 200},
		"image": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = io.WriteString(w, page)
		}), get("/", "br"), 200},
		"encoded": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "br")
			_, _ = io.WriteString(w, page)
		}), get("/", "br"), 200},
		"partial": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Range", "bytes 0-9/100")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, page)
		}), get("/", "br"), 206},
		"not modified": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		}), get("/", "br"), 304},
		"empty": {
			http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}),
			get("/", "br"),
			200,
		},
		"small length": {http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", "500")
			_ = http.NewResponseController(w).Flush()
			_, _ = io.WriteString(w, page[:500])
		}), get("/", "br"), 200},
	}

	rangeReq := get("/", "br")
	rangeReq.Header.Set("Range", "bytes=0-9")
	cases["range"] = struct {
		h      http.Handler
		r      *http.Request
		status int
	}{html(page), rangeReq, 200}

	for name, c := range cases {
		w := serve(Wrap(c.h, Default), c.r)
		if w.Code != c.status || w.Header().Get("Content-Encoding") == "br" && name != "encoded" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
}

// statuses records every status that a handler sends, informational ones too.
type statuses struct {
	*httptest.ResponseRecorder

	sent []int
}

func (s *statuses) WriteHeader(code int) {
	s.sent = append(s.sent, code)
	if code >= http.StatusOK {
		s.ResponseRecorder.WriteHeader(code)
	}
}

func TestSniffAndStatus(t *testing.T) {
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusNotFound)
		w.WriteHeader(http.StatusOK) // Ignored: the status is already set.
		_, _ = io.WriteString(w, "<!doctype html>"+page)
	}), Default)

	w := &statuses{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, get("/", "br"))

	if len(w.sent) != 2 || w.sent[0] != http.StatusEarlyHints || w.Code != http.StatusNotFound ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
		w.Header().Get("Content-Encoding") != "br" {
		t.Errorf("got %v %v", w.sent, w.Header())
	}
}

func TestStream(t *testing.T) {
	events := make(chan string)
	done := make(chan struct{})

	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")

		if u, ok := w.(interface{ Unwrap() http.ResponseWriter }); !ok || u.Unwrap() == nil {
			t.Error("no Unwrap")
		}

		rc := http.NewResponseController(w)
		_ = rc.Flush()

		for e := range events {
			_, _ = io.WriteString(w, e)
			_ = rc.Flush()
			done <- struct{}{}
		}
	}), Default)

	w := httptest.NewRecorder()

	go func() {
		h.ServeHTTP(w, get("/results", "br"))
		close(done)
	}()

	events <- "event: datastar-patch-elements\ndata: elements <p>one</p>\n\n"
	<-done

	// The flushed event can be decoded before the stream ends.
	b, _ := io.ReadAll(brotli.NewReader(bytes.NewReader(w.Body.Bytes())))
	if !bytes.Contains(b, []byte("<p>one</p>")) || !w.Flushed {
		t.Errorf("first event not flushed: %q", b)
	}

	close(events)
	<-done

	if w.Header().Get("Content-Encoding") != "br" {
		t.Errorf("headers: %v", w.Header())
	}
}

func TestPlainFlush(t *testing.T) {
	h := Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = io.WriteString(w, "x")
		_ = http.NewResponseController(w).Flush()
		_, _ = io.WriteString(w, "y")
	}), Default)

	w := serve(h, get("/", "br"))
	if w.Body.String() != "xy" || !w.Flushed {
		t.Errorf("body %q flushed %v", w.Body.String(), w.Flushed)
	}
}

func staticFile(calls *int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*calls++

		w.Header().Set("Content-Type", "text/css")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("Content-Length", "99999")
		// A static file is not streamed: the flush waits for the whole file.
		_ = http.NewResponseController(w).Flush()
		_, _ = io.WriteString(w, body)
	})
}

func TestStatic(t *testing.T) {
	calls := 0
	h := Wrap(staticFile(&calls, page), Default)

	for _, enc := range []string{"br", "gzip"} {
		first := serve(h, get("/static/app.css?v=1", enc))
		second := serve(h, get("/static/app.css?v=1", enc))

		if decode(t, first) != page || decode(t, second) != page ||
			second.Header().Get("Content-Encoding") != enc ||
			second.Header().Get("Cache-Control") == "" {
			t.Errorf("%s: %v / %v", enc, first.Header(), second.Header())
		}
	}

	if calls != 2 {
		t.Errorf("handler ran %d times, want 2 (once per encoding)", calls)
	}

	// A conditional request runs the handler, so it can answer 304.
	r := get("/static/app.css?v=1", "br")
	r.Header.Set("If-None-Match", `"x"`)
	serve(h, r)

	if calls != 3 {
		t.Errorf("conditional request: %d calls", calls)
	}

	// Storing the same key twice keeps the first entry.
	m, _ := h.(*middleware)
	size := m.size
	m.store("br /static/app.css?v=1", http.Header{}, []byte("x"))

	if m.size != size {
		t.Error("the second store changed the cache")
	}
}

func TestStaticLimits(t *testing.T) {
	calls := 0
	cfg := Default
	cfg.MaxEntry = 2048

	h := Wrap(staticFile(&calls, page), cfg)

	// Too large to keep: compressed live and not stored.
	w := serve(h, get("/static/big.css", "br"))
	serve(h, get("/static/big.css", "br"))

	if decode(t, w) != page || calls != 2 {
		t.Errorf("large file: %d calls", calls)
	}

	calls = 0
	cfg = Default
	cfg.CacheBytes = 10

	h = Wrap(staticFile(&calls, page), cfg)
	serve(h, get("/static/a.css", "br"))
	serve(h, get("/static/a.css", "br"))

	if calls != 2 {
		t.Errorf("full cache: %d calls", calls)
	}
}

func TestBadGzipLevel(t *testing.T) {
	cfg := Default
	cfg.Gzip = 42

	defer func() {
		if recover() == nil {
			t.Error("no panic for gzip level 42")
		}
	}()

	serve(Wrap(html(page), cfg), get("/", "gzip"))
}
