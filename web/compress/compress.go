// Package compress compresses the responses of a Go service (ADR 0011).
//
// A Cloud Run service wraps its routes once, inside the rate limit, so that a
// refused request costs no compression:
//
//	return limit(compress.Wrap(securityHeaders(mux), compress.Default))
//
// The client's Accept-Encoding picks brotli, then gzip, then no compression.
// The middleware compresses two kinds of response in two ways:
//
//   - A versioned static file, which has "immutable" in its Cache-Control, is
//     compressed once at the best level and kept in memory. Later requests for
//     the same URL get the stored bytes and do not run the handler.
//   - Any other response, such as a page or a Datastar event stream, is
//     compressed as it is written, at a fast level. Flush sends each event.
//
// The middleware does not compress a response that is already encoded, that
// is smaller than Config.MinSize, or whose type does not compress (images,
// fonts, video, archives). It does not touch HEAD and Range requests.
package compress

import (
	"bytes"
	"compress/gzip"
	"io"
	"maps"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
)

// Encodings, in the order of preference.
const (
	encBrotli = "br"
	encGzip   = "gzip"
)

// Config holds the levels and the sizes of the middleware.
type Config struct {
	// Brotli is the brotli level of a live response.
	Brotli int
	// Gzip is the gzip level of a live response.
	Gzip int
	// MinSize is the smallest body that is compressed, in bytes.
	MinSize int
	// MaxEntry is the largest static file that is kept, in bytes. A larger
	// immutable file is compressed live.
	MaxEntry int
	// CacheBytes is the most bytes that the static cache keeps.
	CacheBytes int
}

// Default compresses live responses at brotli 5 and gzip 6, and keeps up to
// 32 MiB of static files compressed at brotli 11 and gzip 9. On a 123 KB
// gallery page, brotli 5 takes about 1 ms and sends 12% of the bytes.
var Default = Config{
	Brotli:     5,
	Gzip:       gzip.DefaultCompression,
	MinSize:    1024,
	MaxEntry:   4 << 20,
	CacheBytes: 32 << 20,
}

// Wrap returns next with its responses compressed.
func Wrap(next http.Handler, cfg Config) http.Handler {
	m := &middleware{next: next, cfg: cfg, cache: map[string]*entry{}}
	m.brotli.New = func() any { return brotli.NewWriterLevel(io.Discard, cfg.Brotli) }
	m.gzip.New = func() any {
		w, err := gzip.NewWriterLevel(io.Discard, cfg.Gzip)
		if err != nil {
			// An invalid level is a programming error in the Config.
			panic(err)
		}

		return w
	}

	return m
}

type middleware struct {
	next   http.Handler
	cfg    Config
	brotli sync.Pool
	gzip   sync.Pool

	mu    sync.Mutex
	cache map[string]*entry
	size  int
}

// entry is a stored, compressed static file.
type entry struct {
	header http.Header
	body   []byte
}

func (m *middleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Accept-Encoding")

	enc := negotiate(r.Header.Get("Accept-Encoding"))
	if enc == "" || r.Method == http.MethodHead || r.Header.Get("Range") != "" {
		m.next.ServeHTTP(w, r)

		return
	}

	key := enc + " " + r.URL.RequestURI()
	cacheable := r.Method == http.MethodGet &&
		r.Header.Get("If-None-Match") == "" && r.Header.Get("If-Modified-Since") == ""

	if cacheable && m.serveCached(w, key) {
		return
	}

	cw := &writer{m: m, w: w, enc: enc, key: key, cacheable: cacheable, status: http.StatusOK}
	defer cw.finish()

	m.next.ServeHTTP(cw, r)
}

func (m *middleware) serveCached(w http.ResponseWriter, key string) bool {
	m.mu.Lock()
	e, ok := m.cache[key]
	m.mu.Unlock()

	if !ok {
		return false
	}

	h := w.Header()
	maps.Copy(h, e.header)

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(e.body)

	return true
}

func (m *middleware) store(key string, h http.Header, body []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.cache[key]; ok || m.size+len(body) > m.cfg.CacheBytes {
		return
	}

	m.cache[key] = &entry{header: h.Clone(), body: body}
	m.size += len(body)
}

// negotiate returns the encoding to use for an Accept-Encoding header, or ""
// for none.
func negotiate(accept string) string {
	var brotliOK, gzipOK, anyOK bool

	for part := range strings.SplitSeq(accept, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if !acceptable(params) {
			continue
		}

		switch strings.ToLower(strings.TrimSpace(name)) {
		case encBrotli:
			brotliOK = true
		case encGzip:
			gzipOK = true
		case "*":
			anyOK = true
		}
	}

	switch {
	case brotliOK || anyOK:
		return encBrotli
	case gzipOK:
		return encGzip
	default:
		return ""
	}
}

// acceptable reports whether the parameters of one Accept-Encoding entry
// leave its quality above zero.
func acceptable(params string) bool {
	for p := range strings.SplitSeq(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok || strings.TrimSpace(k) != "q" {
			continue
		}

		q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)

		return err == nil && q > 0
	}

	return true
}

// compressible reports whether a Content-Type compresses well.
func compressible(contentType string) bool {
	t, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}

	switch {
	case strings.HasPrefix(t, "text/"),
		strings.HasSuffix(t, "json"),
		strings.HasSuffix(t, "xml"),
		strings.HasSuffix(t, "javascript"),
		t == "application/wasm":
		return true
	default:
		return false
	}
}

// mode is what the writer does with the body.
type mode int

const (
	undecided mode = iota // buffer until the body is large enough to decide
	plain                 // write the body unchanged
	live                  // compress the body as it is written
	static                // buffer the whole body, compress it once, store it
)

// encoder is a brotli or gzip writer.
type encoder interface {
	io.WriteCloser
	Flush() error
	Reset(w io.Writer)
}

type writer struct {
	m         *middleware
	w         http.ResponseWriter
	enc       string
	key       string
	cacheable bool

	status      int
	wroteHeader bool
	mode        mode
	buf         []byte
	encoder     encoder
}

func (cw *writer) Header() http.Header { return cw.w.Header() }

// Unwrap gives http.ResponseController the underlying writer.
func (cw *writer) Unwrap() http.ResponseWriter { return cw.w }

func (cw *writer) WriteHeader(status int) {
	if status < http.StatusOK {
		cw.w.WriteHeader(status)

		return
	}

	if cw.wroteHeader {
		return
	}

	cw.wroteHeader = true
	cw.status = status
}

func (cw *writer) Write(p []byte) (int, error) {
	cw.WriteHeader(http.StatusOK)

	switch cw.mode {
	case plain:
		return cw.w.Write(p)
	case live:
		return cw.encoder.Write(p)
	case static:
		if len(cw.buf)+len(p) <= cw.m.cfg.MaxEntry {
			cw.buf = append(cw.buf, p...)

			return len(p), nil
		}

		// Too large to keep: compress it live instead.
		cw.startLive()

		return cw.encoder.Write(p)
	default:
		cw.buf = append(cw.buf, p...)
		if len(cw.buf) >= cw.m.cfg.MinSize {
			cw.decide(false)
		}

		return len(p), nil
	}
}

// Flush sends what was written so far, so that each event of a stream
// reaches the client.
func (cw *writer) Flush() {
	cw.WriteHeader(http.StatusOK)

	if cw.mode == undecided {
		cw.decide(false)
	}

	if cw.mode == live {
		_ = cw.encoder.Flush()
	}

	if cw.mode != static {
		_ = http.NewResponseController(cw.w).Flush()
	}
}

// decide picks the mode from the status and the headers. At the end of the
// body, final is true and a small body is sent plain.
func (cw *writer) decide(final bool) {
	h := cw.w.Header()

	if h.Get("Content-Type") == "" && len(cw.buf) > 0 {
		// Set it before compressing, or net/http sniffs the compressed bytes.
		h.Set("Content-Type", http.DetectContentType(cw.buf))
	}

	length, err := strconv.Atoi(h.Get("Content-Length"))
	small := final && len(cw.buf) < cw.m.cfg.MinSize ||
		err == nil && length < cw.m.cfg.MinSize

	switch {
	case cw.status == http.StatusNoContent || cw.status == http.StatusNotModified,
		h.Get("Content-Encoding") != "",
		h.Get("Content-Range") != "",
		!compressible(h.Get("Content-Type")),
		small:
		cw.startPlain()
	case cw.cacheable && cw.status == http.StatusOK &&
		strings.Contains(h.Get("Cache-Control"), "immutable"):
		cw.mode = static
	default:
		cw.startLive()
	}
}

func (cw *writer) startPlain() {
	cw.mode = plain
	cw.w.WriteHeader(cw.status)

	if len(cw.buf) > 0 {
		_, _ = cw.w.Write(cw.buf)
		cw.buf = nil
	}
}

func (cw *writer) setEncoded() {
	h := cw.w.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", cw.enc)

	// The compressed bytes are a different representation of the resource.
	if etag := h.Get("ETag"); strings.HasPrefix(etag, `"`) {
		h.Set("ETag", "W/"+etag)
	}
}

func (cw *writer) startLive() {
	cw.mode = live
	cw.setEncoded()
	cw.w.WriteHeader(cw.status)

	if cw.enc == encBrotli {
		cw.encoder, _ = cw.m.brotli.Get().(*brotli.Writer)
	} else {
		cw.encoder, _ = cw.m.gzip.Get().(*gzip.Writer)
	}

	cw.encoder.Reset(cw.w)

	if len(cw.buf) > 0 {
		_, _ = cw.encoder.Write(cw.buf)
		cw.buf = nil
	}
}

// finish ends the response after the handler returns.
func (cw *writer) finish() {
	if !cw.wroteHeader {
		// The handler wrote nothing: send its status and headers unchanged.
		cw.w.WriteHeader(cw.status)

		return
	}

	if cw.mode == undecided {
		cw.decide(true)
	}

	switch cw.mode {
	case live:
		_ = cw.encoder.Close()

		cw.encoder.Reset(io.Discard)

		if cw.enc == encBrotli {
			cw.m.brotli.Put(cw.encoder)
		} else {
			cw.m.gzip.Put(cw.encoder)
		}
	case static:
		cw.finishStatic()
	}
}

// finishStatic compresses the whole static file at the best level, stores
// it, and sends it.
func (cw *writer) finishStatic() {
	body := best(cw.enc, cw.buf)

	cw.setEncoded()
	cw.m.store(cw.key, cw.w.Header(), body)
	cw.w.WriteHeader(cw.status)
	_, _ = cw.w.Write(body)
}

// best compresses b at the best level of enc.
func best(enc string, b []byte) []byte {
	var out bytes.Buffer

	var w io.WriteCloser = brotli.NewWriterLevel(&out, brotli.BestCompression)
	if enc == encGzip {
		w, _ = gzip.NewWriterLevel(&out, gzip.BestCompression)
	}

	_, _ = w.Write(b)
	_ = w.Close()

	return out.Bytes()
}
