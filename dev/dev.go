// Package dev runs a site for local work with live reload, for a `mage dev`
// target. It builds the site and runs it on a free port behind a proxy on
// Options.Port. When a file in a watched folder changes, it builds the site
// again, starts the new build, and reloads each open page. A failed build
// prints its error and keeps the last good server.
//
// A magefile uses it like this:
//
//	// Dev runs the site at http://localhost:8080 and reloads it on each change.
//	func Dev(ctx context.Context) error {
//		return dev.Run(ctx, dev.Options{
//			Main:     "./cmd/search",
//			Generate: Templ,
//		})
//	}
//
// The proxy asks the site for uncompressed pages and adds a small script to
// each HTML page. The script listens for the reload events of the proxy.
package dev

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Options say how to build and run the site.
type Options struct {
	// Main is the package of the server, such as "./cmd/search".
	Main string
	// Args are the arguments of the server.
	Args []string
	// Env are more variables of the server, as "KEY=value". The server
	// also gets the variables of mage, and PORT.
	Env []string
	// Port is the port of the proxy, the URL to open. The default is
	// $DEV_PORT, else 8080.
	Port int
	// Health is the path that answers 200 when the server is ready. The
	// default is "/health".
	Health string
	// Watch are the folders to watch. The default is "internal" and "cmd".
	Watch []string
	// Generate runs after a .templ file changes, before the build, such as
	// the Templ target of the magefile.
	Generate func() error
}

// reloadPath is the event stream of the reload events.
const reloadPath = "/__dev/reload"

const script = `<script>new EventSource("` + reloadPath + `").onmessage = () => location.reload();</script>`

// Run builds and runs the site until ctx ends.
func Run(ctx context.Context, o Options) error {
	o = o.defaults()

	bin := filepath.Join(os.TempDir(), "mage-dev-"+strconv.Itoa(os.Getpid()))
	defer func() { _ = os.Remove(bin) }()

	s := &site{o: o, bin: bin, hub: newHub()}
	srv := &http.Server{Handler: s.proxy(), ReadHeaderTimeout: 10 * time.Second}

	// macOS lets a listener on one address share the port with a listener
	// on every address, so ask the port first.
	if c, err := net.DialTimeout(
		"tcp",
		"localhost:"+strconv.Itoa(o.Port),
		time.Second,
	); err == nil {
		_ = c.Close()

		return fmt.Errorf("dev: port %d is in use; set DEV_PORT to another port", o.Port)
	}

	// Listen on both loopback addresses, since localhost can resolve to
	// either: a server on one of them is a conflict too.
	for _, host := range []string{"127.0.0.1", "::1"} {
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(o.Port)))
		if err != nil {
			if host == "::1" && !errors.Is(err, syscall.EADDRINUSE) {
				continue // The machine has no IPv6.
			}

			_ = srv.Close()

			return fmt.Errorf(
				"dev: port %d is in use; set DEV_PORT to another port: %w",
				o.Port,
				err,
			)
		}

		go func() { _ = srv.Serve(ln) }()
	}

	defer func() { _ = srv.Close() }()

	if err := s.restart(ctx, false); err != nil {
		return err
	}

	defer s.stop()

	fmt.Printf("dev: http://localhost:%d (Ctrl-C to stop)\n", o.Port)

	return s.watch(ctx)
}

func (o Options) defaults() Options {
	if o.Port == 0 {
		o.Port = 8080
		if p, err := strconv.Atoi(os.Getenv("DEV_PORT")); err == nil && p > 0 {
			o.Port = p
		}
	}

	if o.Health == "" {
		o.Health = "/health"
	}

	if len(o.Watch) == 0 {
		o.Watch = []string{"internal", "cmd"}
	}

	return o
}

// site is the running server and its build.
type site struct {
	o    Options
	bin  string
	hub  *hub
	mu   sync.Mutex
	cmd  *exec.Cmd
	addr atomic.Pointer[url.URL] // the running server
}

// restart builds the site and swaps the running server for the new build.
// After a failed build the old server keeps running.
func (s *site) restart(ctx context.Context, templ bool) error {
	if templ && s.o.Generate != nil {
		if err := s.o.Generate(); err != nil {
			return fmt.Errorf("dev: generate: %w", err)
		}
	}

	build := exec.CommandContext(ctx, "go", "build", "-o", s.bin+".new", s.o.Main)
	build.Stdout, build.Stderr = os.Stdout, os.Stderr

	if err := build.Run(); err != nil {
		return fmt.Errorf("dev: build: %w", err)
	}

	if err := os.Rename(s.bin+".new", s.bin); err != nil {
		return err
	}

	port, err := freePort()
	if err != nil {
		return err
	}

	s.stop()

	cmd := exec.CommandContext(ctx, s.bin, s.o.Args...)
	cmd.Env = append(append(os.Environ(), s.o.Env...), "PORT="+strconv.Itoa(port))
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("dev: start: %w", err)
	}

	s.mu.Lock()
	s.cmd = cmd
	s.mu.Unlock()

	base := "http://localhost:" + strconv.Itoa(port)
	if err := waitUp(ctx, base+s.o.Health); err != nil {
		return err
	}

	u, err := url.Parse(base)
	if err != nil {
		return err
	}

	s.addr.Store(u)

	return nil
}

func (s *site) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
		_ = s.cmd.Wait()
	}

	s.cmd = nil
}

// watch polls the watched folders and restarts the site after a change.
func (s *site) watch(ctx context.Context) error {
	last := s.snapshot()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(300 * time.Millisecond):
		}

		now := s.snapshot()

		changed := diff(last, now)
		if len(changed) == 0 {
			continue
		}

		last = now
		templ := slices.ContainsFunc(
			changed,
			func(p string) bool { return strings.HasSuffix(p, ".templ") },
		)

		fmt.Printf("dev: %s changed\n", strings.Join(changed, ", "))

		if err := s.restart(ctx, templ); err != nil {
			fmt.Fprintln(os.Stderr, err)

			continue
		}

		// The generated files of a templ run are not changes of their own.
		last = s.snapshot()

		s.hub.send()
	}
}

// snapshot returns the modification times of the watched files. It skips
// the generated templ files, which follow from the .templ files.
func (s *site) snapshot() map[string]time.Time {
	out := map[string]time.Time{}

	for _, dir := range s.o.Watch {
		// A file that goes away during the walk is not an error: the walk
		// skips it.
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && !strings.HasSuffix(p, "_templ.go") {
				if info, ierr := d.Info(); ierr == nil {
					out[p] = info.ModTime()
				}
			}

			return nil
		})
	}

	return out
}

func diff(a, b map[string]time.Time) []string {
	var out []string

	for p, t := range b {
		if !a[p].Equal(t) {
			out = append(out, p)
		}
	}

	for p := range a {
		if _, ok := b[p]; !ok {
			out = append(out, p)
		}
	}

	slices.Sort(out)

	return out
}

// proxy passes each request to the running server, and adds the reload
// script to each HTML page.
func (s *site) proxy() http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(s.addr.Load())
			r.Out.Host = r.In.Host
			// A compressed page would hide the </body> tag.
			r.Out.Header.Set("Accept-Encoding", "identity")
		},
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
				return nil
			}

			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if err != nil {
				return err
			}

			if i := bytes.LastIndex(body, []byte("</body>")); i >= 0 {
				body = slices.Concat(body[:i], []byte(script), body[i:])
			}

			resp.Body = io.NopCloser(bytes.NewReader(body))
			resp.ContentLength = int64(len(body))
			resp.Header.Set("Content-Length", strconv.Itoa(len(body)))

			return nil
		},
	}

	mux := http.NewServeMux()
	mux.Handle(reloadPath, s.hub)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if s.addr.Load() == nil {
			http.Error(w, "dev: the site is starting", http.StatusServiceUnavailable)

			return
		}

		rp.ServeHTTP(w, r)
	})

	return mux
}

// hub sends the reload events to the open pages.
type hub struct {
	mu   sync.Mutex
	subs map[chan struct{}]bool
}

func newHub() *hub { return &hub{subs: map[chan struct{}]bool{}} }

func (h *hub) send() {
	h.mu.Lock()
	defer h.mu.Unlock()

	for c := range h.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", http.StatusInternalServerError)

		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	f.Flush()

	c := make(chan struct{}, 1)

	h.mu.Lock()
	h.subs[c] = true
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.subs, c)
		h.mu.Unlock()
	}()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-c:
			_, _ = io.WriteString(w, "data: reload\n\n")
			f.Flush()
		}
	}
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		return 0, err
	}

	defer func() { _ = l.Close() }()

	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("dev: no TCP address")
	}

	return addr.Port, nil
}

// waitUp waits until the URL answers 200, for up to 60 seconds.
func waitUp(ctx context.Context, u string) error {
	for range 240 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}

		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()

			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}

	return fmt.Errorf("dev: the site did not start: %s", u)
}
