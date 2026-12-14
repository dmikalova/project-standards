package dev

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProxyAddsTheReloadScript(t *testing.T) {
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("the proxy asks for a compressed page")
		}

		if r.URL.Path == "/data.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"body":"</body>"}`)

			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><body><p>hi</p></body></html>")
	}))
	defer app.Close()

	s := &site{hub: newHub()}
	s.addr.Store(mustURL(t, app.URL))

	px := httptest.NewServer(s.proxy())
	defer px.Close()

	resp, err := http.Get(px.URL + "/")
	if err != nil {
		t.Fatal(err)
	}

	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	want := "<html><body><p>hi</p>" + script + "</body></html>"
	if string(body) != want || resp.ContentLength != int64(len(want)) {
		t.Errorf("page = %q (length %d)", body, resp.ContentLength)
	}

	resp, err = http.Get(px.URL + "/data.json")
	if err != nil {
		t.Fatal(err)
	}

	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if string(body) != `{"body":"</body>"}` {
		t.Errorf("the proxy changed JSON: %q", body)
	}
}

func TestReloadEvent(t *testing.T) {
	s := &site{hub: newHub()}
	s.addr.Store(mustURL(t, "http://localhost:1"))

	px := httptest.NewServer(s.proxy())
	defer px.Close()

	resp, err := http.Get(px.URL + reloadPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()

	got := make(chan string, 1)

	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		got <- line
	}()

	// The page subscribes before the first event.
	for range 100 {
		s.hub.mu.Lock()
		n := len(s.hub.subs)
		s.hub.mu.Unlock()

		if n > 0 {
			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	s.hub.send()

	select {
	case line := <-got:
		if !strings.HasPrefix(line, "data: reload") {
			t.Errorf("event = %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Error("no reload event")
	}
}

func TestDiff(t *testing.T) {
	t0 := time.Unix(0, 0)
	t1 := time.Unix(1, 0)
	a := map[string]time.Time{"a": t0, "b": t0, "c": t0}
	b := map[string]time.Time{"a": t0, "b": t1, "d": t0}

	if got := diff(a, b); !slices.Equal(got, []string{"b", "c", "d"}) {
		t.Errorf("diff = %q", got)
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()

	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}

	return u
}
