package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pxmr/oneport/internal/config"
)

func TestHostOnly(t *testing.T) {
	cases := map[string]string{
		"a.localhost":      "a.localhost",
		"A.LocalHost":      "a.localhost",
		"a.localhost:7357": "a.localhost",
		"127.0.0.1:7357":   "127.0.0.1",
		"[::1]:7357":       "::1",
		"[::1]":            "::1",
		"::1":              "::1",
		" [::1]:7357 ":     "::1",
		"":                 "",
	}

	for input, want := range cases {
		if got := hostOnly(input); got != want {
			t.Errorf("hostOnly(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestRoute(t *testing.T) {
	phone := 5220
	s := newState(&config.Config{
		Port:  7357,
		Phone: &phone,
		Apps:  map[string]int{"app.localhost": 5200},
	}, 7357, io.Discard, io.Discard)

	cases := []struct {
		host   string
		target int
		ok     bool
	}{
		{"app.localhost", 5200, true},
		{"app.localhost:7357", 5200, true},
		{"APP.LOCALHOST", 5200, true},
		{"127.0.0.1:7357", 5220, true},
		{"[::1]:7357", 5220, true},
		{"localhost", 5220, true},
		{"nope.localhost", 0, false},
	}

	for _, tc := range cases {
		target, ok := s.route(tc.host)
		if ok != tc.ok || target != tc.target {
			t.Errorf("route(%q) = (%d, %v), want (%d, %v)", tc.host, target, ok, tc.target, tc.ok)
		}
	}
}

// --- harness -------------------------------------------------------------

// lockedBuffer is a bytes.Buffer safe for the watcher goroutine and the test
// to use at the same time.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type testProxy struct {
	server *httptest.Server
	state  *state
	out    *lockedBuffer
	errOut *lockedBuffer
}

func newTestProxy(t *testing.T, cfg *config.Config) *testProxy {
	t.Helper()

	out := &lockedBuffer{}
	errOut := &lockedBuffer{}
	s := newState(cfg, 7357, out, errOut)
	srv := httptest.NewServer(&handler{
		state:     s,
		transport: &http.Transport{Proxy: nil},
	})
	t.Cleanup(srv.Close)

	port := srv.Listener.Addr().(*net.TCPAddr).Port
	s.mu.Lock()
	s.listening = port
	s.mu.Unlock()

	return &testProxy{server: srv, state: s, out: out, errOut: errOut}
}

type proxyResponse struct {
	status int
	header http.Header
	body   []byte
}

func (p *testProxy) do(t *testing.T, host, method, path string, headers map[string]string, body string) proxyResponse {
	t.Helper()

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, p.server.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return proxyResponse{status: res.StatusCode, header: res.Header, body: data}
}

type upstreamRequest struct {
	method string
	host   string
	url    string
	header http.Header
	body   string
}

type testUpstream struct {
	*httptest.Server
	mu       sync.Mutex
	requests []upstreamRequest
}

func newUpstream(t *testing.T) *testUpstream {
	t.Helper()

	u := &testUpstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			fmt.Fprint(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
			return
		}

		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.requests = append(u.requests, upstreamRequest{
			method: r.Method,
			host:   r.Host,
			url:    r.URL.RequestURI(),
			header: r.Header.Clone(),
			body:   string(body),
		})
		u.mu.Unlock()

		u.respond(w, r)
	}))
	t.Cleanup(u.Server.Close)
	return u
}

func (u *testUpstream) respond(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/status/"):
		code, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/status/"))
		w.WriteHeader(code)

	case r.URL.Path == "/stream":
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{"one:", "two:", "three"} {
			fmt.Fprint(w, chunk)
			w.(http.Flusher).Flush()
			time.Sleep(5 * time.Millisecond)
		}

	case r.URL.Path == "/slow":
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "first:")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(300 * time.Millisecond):
			fmt.Fprint(w, "last")
		case <-r.Context().Done():
		}

	case r.URL.Path == "/drop":
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "partial")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)

	case r.URL.Path == "/big":
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(bytes.Repeat([]byte("a"), 1<<20))

	case r.URL.Path == "/hop":
		w.Header().Set("Connection", "X-Up-Hop")
		w.Header().Set("X-Up-Hop", "1")
		fmt.Fprint(w, "upstream")

	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "upstream up host=%s", r.Host)
	}
}

func (u *testUpstream) last(t *testing.T) upstreamRequest {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.requests) == 0 {
		t.Fatal("upstream received no requests")
	}
	return u.requests[len(u.requests)-1]
}

func (u *testUpstream) port() int {
	return u.Server.Listener.Addr().(*net.TCPAddr).Port
}

func isUpgradeResponse(t *testing.T, conn net.Conn, host string) *bufio.Reader {
	t.Helper()

	_, _ = fmt.Fprintf(conn, "GET / HTTP/1.1\r\n"+
		"Host: %s\r\n"+
		"Connection: Upgrade\r\n"+
		"Upgrade: websocket\r\n"+
		"Sec-WebSocket-Version: 13\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", host)

	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("reading status: %v", err)
	}
	if !strings.Contains(status, " 101 ") {
		t.Fatalf("status = %q, want 101", strings.TrimSpace(status))
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading headers: %v", err)
		}
		if line == "\r\n" {
			return reader
		}
	}
}

func writeConfig(t *testing.T, path string, cfg map[string]any) {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, timeout time.Duration, message string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", message)
}

func watchingProxy(t *testing.T, cfg map[string]any) (*testProxy, string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, "proxy.json")
	writeConfig(t, path, cfg)

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	out := &lockedBuffer{}
	errOut := &lockedBuffer{}
	s := newState(loaded, loaded.Port, out, errOut)
	srv := httptest.NewServer(&handler{
		state:     s,
		transport: &http.Transport{Proxy: nil},
	})
	t.Cleanup(srv.Close)
	s.mu.Lock()
	s.listening = srv.Listener.Addr().(*net.TCPAddr).Port
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go newConfigWatcher(path).watch(ctx, s, 5*time.Millisecond)

	return &testProxy{server: srv, state: s, out: out, errOut: errOut}, path
}

// --- HTTP surface --------------------------------------------------------

func TestRoutesByHostAndPreservesHost(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"a.localhost": up.port()},
	})

	res := p.do(t, "a.localhost:7357", http.MethodGet, "/", nil, "")

	if res.status != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.status)
	}
	if got := up.last(t); got.host != "a.localhost:7357" {
		t.Errorf("upstream Host = %q, want a.localhost:7357", got.host)
	}
}

func TestUnknownHostListsKnownHosts(t *testing.T) {
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"a.localhost": 5200},
	})

	res := p.do(t, "nope.localhost", http.MethodGet, "/", nil, "")

	if res.status != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", res.status)
	}
	body := string(res.body)
	if !strings.Contains(body, "No app for nope.localhost") || !strings.Contains(body, "a.localhost") {
		t.Errorf("404 body = %q", body)
	}
}

func TestUpstreamDownReturns502(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"dead.localhost": deadPort},
	})

	res := p.do(t, "dead.localhost", http.MethodGet, "/", nil, "")

	if res.status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", res.status)
	}
	body := string(res.body)
	if !strings.Contains(body, "failed") || !strings.Contains(body, "not just ::1") {
		t.Errorf("502 body = %q", body)
	}
}

func TestWebSocketUpgradeTunnels(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"ws.localhost": up.port()},
	})

	conn, err := net.Dial("tcp", p.server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	reader := isUpgradeResponse(t, conn, "ws.localhost")

	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, 4)
	if _, err := io.ReadFull(reader, echo); err != nil {
		t.Fatal(err)
	}
	if string(echo) != "ping" {
		t.Errorf("echo = %q, want ping", echo)
	}
}

func TestUnknownHostUpgradeIsClosed(t *testing.T) {
	p := newTestProxy(t, &config.Config{Port: 7357, Apps: map[string]int{}})

	conn, err := net.Dial("tcp", p.server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	_, _ = fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: nope.localhost\r\n"+
		"Connection: Upgrade\r\nUpgrade: websocket\r\n\r\n")

	buf := make([]byte, 1)
	n, err := conn.Read(buf)
	if err == nil && n > 0 {
		t.Fatalf("expected the socket to close, read %q", buf[:n])
	}
}

func TestStripsHopByHopHeaders(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"hop.localhost": up.port()},
	})

	res := p.do(t, "hop.localhost", http.MethodGet, "/hop", map[string]string{
		"Connection":          "X-Hop, keep-alive",
		"X-Hop":               "secret",
		"Te":                  "trailers",
		"Proxy-Authorization": "Basic czNjcjN0",
	}, "")

	seen := up.last(t)
	if _, ok := seen.header["X-Hop"]; ok {
		t.Error("X-Hop was named in Connection and must not reach the upstream")
	}
	if _, ok := seen.header["Proxy-Authorization"]; ok {
		t.Error("Proxy-Authorization is hop-by-hop")
	}
	if got := seen.header.Get("Te"); got != "" && got != "trailers" {
		t.Errorf("TE = %q, want empty or trailers", got)
	}
	if got := res.header.Get("X-Up-Hop"); got != "" {
		t.Errorf("response hop-by-hop header leaked: X-Up-Hop = %q", got)
	}
}

func TestForwardsMethodPathQueryAndBody(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"echo.localhost": up.port()},
	})

	p.do(t, "echo.localhost", http.MethodPost, "/echo/one?x=1&y=two", map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}, "hello=world")

	seen := up.last(t)
	if seen.method != http.MethodPost {
		t.Errorf("method = %q, want POST", seen.method)
	}
	if seen.url != "/echo/one?x=1&y=two" {
		t.Errorf("url = %q", seen.url)
	}
	if seen.body != "hello=world" {
		t.Errorf("body = %q", seen.body)
	}
	if got := seen.header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
		t.Errorf("content-type = %q", got)
	}
}

func TestHEADHasNoBody(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"head.localhost": up.port()},
	})

	res := p.do(t, "head.localhost", http.MethodHead, "/", nil, "")

	if res.status != http.StatusOK || len(res.body) != 0 {
		t.Errorf("HEAD = %d with %d bytes, want 200 with 0", res.status, len(res.body))
	}
	if got := up.last(t).method; got != http.MethodHead {
		t.Errorf("upstream method = %q, want HEAD", got)
	}
}

func Test204And304HaveNoBody(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"status.localhost": up.port()},
	})

	for _, status := range []int{http.StatusNoContent, http.StatusNotModified} {
		res := p.do(t, "status.localhost", http.MethodGet, fmt.Sprintf("/status/%d", status), nil, "")
		if res.status != status {
			t.Errorf("status = %d, want %d", res.status, status)
		}
		if len(res.body) != 0 {
			t.Errorf("%d had a %d-byte body", status, len(res.body))
		}
	}
}

func TestStreamsChunkedResponse(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"s.localhost": up.port()},
	})

	res := p.do(t, "s.localhost", http.MethodGet, "/stream", nil, "")

	if got := string(res.body); got != "one:two:three" {
		t.Errorf("body = %q", got)
	}
	if got := res.header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("content-type = %q", got)
	}
}

func TestForwardsLargeBody(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"big.localhost": up.port()},
	})

	res := p.do(t, "big.localhost", http.MethodGet, "/big", nil, "")

	if len(res.body) != 1<<20 {
		t.Fatalf("body = %d bytes, want %d", len(res.body), 1<<20)
	}
	for i, b := range res.body {
		if b != 'a' {
			t.Fatalf("byte %d = %q, want 'a'", i, b)
		}
	}
}

func TestSurvivesClientAbort(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"slow.localhost": up.port()},
	})

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.server.URL+"/slow", nil)
	req.Host = "slow.localhost"
	res, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := res.Body.Read(buf); err != nil {
		t.Fatal(err)
	}
	cancel()
	_ = res.Body.Close()

	after := p.do(t, "slow.localhost", http.MethodGet, "/status/204", nil, "")
	if after.status != http.StatusNoContent {
		t.Fatalf("proxy stopped serving after a client abort: %d", after.status)
	}
}

func TestSurvivesUpstreamDropAfterHeaders(t *testing.T) {
	up := newUpstream(t)
	p := newTestProxy(t, &config.Config{
		Port: 7357,
		Apps: map[string]int{"drop.localhost": up.port()},
	})

	req, _ := http.NewRequest(http.MethodGet, p.server.URL+"/drop", nil)
	req.Host = "drop.localhost"
	res, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err == nil {
		_, err = io.ReadAll(res.Body)
		_ = res.Body.Close()
	}
	if err == nil {
		t.Fatal("expected the broken response to surface as an error")
	}

	after := p.do(t, "drop.localhost", http.MethodGet, "/status/204", nil, "")
	if after.status != http.StatusNoContent {
		t.Fatalf("proxy stopped serving after an upstream drop: %d", after.status)
	}
}

// --- reload --------------------------------------------------------------

func TestReloadAddsAnApp(t *testing.T) {
	up := newUpstream(t)
	p, path := watchingProxy(t, map[string]any{"apps": map[string]any{}})

	if got := p.do(t, "late.localhost", http.MethodGet, "/", nil, ""); got.status != 404 {
		t.Fatalf("before reload = %d, want 404", got.status)
	}

	writeConfig(t, path, map[string]any{
		"apps": map[string]any{"late.localhost": up.port()},
	})
	waitFor(t, 2*time.Second, "reload did not add the app", func() bool {
		return p.do(t, "late.localhost", http.MethodGet, "/", nil, "").status == 200
	})
}

func TestInvalidJSONKeepsConfig(t *testing.T) {
	up := newUpstream(t)
	p, path := watchingProxy(t, map[string]any{
		"apps": map[string]any{"stable.localhost": up.port()},
	})

	if err := os.WriteFile(path, []byte("{ not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "no rejection was logged", func() bool {
		return strings.Contains(p.errOut.String(), "config not reloaded")
	})

	if got := p.do(t, "stable.localhost", http.MethodGet, "/", nil, ""); got.status != 200 {
		t.Fatalf("previous config was lost: %d", got.status)
	}
}

func TestInvalidValuesAreRejectedAndNamed(t *testing.T) {
	up := newUpstream(t)
	p, path := watchingProxy(t, map[string]any{
		"apps": map[string]any{"good.localhost": up.port()},
	})

	writeConfig(t, path, map[string]any{
		"apps": map[string]any{
			"good.localhost": up.port(),
			"bad.localhost":  "nope",
		},
	})
	waitFor(t, 2*time.Second, "the invalid app was not reported", func() bool {
		return strings.Contains(p.errOut.String(), `apps["bad.localhost"] is not a valid port`)
	})

	if got := p.do(t, "bad.localhost", http.MethodGet, "/", nil, ""); got.status != 404 {
		t.Fatalf("invalid upstream was routed: %d", got.status)
	}
	if got := p.do(t, "good.localhost", http.MethodGet, "/", nil, ""); got.status != 200 {
		t.Fatalf("valid app stopped working: %d", got.status)
	}
}

func TestPortChangeNeedsRestart(t *testing.T) {
	p, path := watchingProxy(t, map[string]any{"apps": map[string]any{}})

	before := p.state.listeningPort()
	writeConfig(t, path, map[string]any{
		"port": before + 1,
		"apps": map[string]any{},
	})
	waitFor(t, 2*time.Second, "no restart hint was logged", func() bool {
		return strings.Contains(p.errOut.String(), "restart oneport-proxy")
	})

	if after := p.state.listeningPort(); after != before {
		t.Errorf("listening port = %d, want %d (a reload must not move it)", after, before)
	}
}

func TestReloadAfterAtomicRename(t *testing.T) {
	up := newUpstream(t)
	p, path := watchingProxy(t, map[string]any{"apps": map[string]any{}})

	temporary := path + ".tmp"
	writeConfig(t, temporary, map[string]any{
		"apps": map[string]any{"renamed.localhost": up.port()},
	})
	if err := os.Rename(temporary, path); err != nil {
		t.Fatal(err)
	}

	waitFor(t, 2*time.Second, "rename was not picked up", func() bool {
		return p.do(t, "renamed.localhost", http.MethodGet, "/", nil, "").status == 200
	})
}

func TestKeepsServingWhenConfigIsDeleted(t *testing.T) {
	up := newUpstream(t)
	p, path := watchingProxy(t, map[string]any{
		"apps": map[string]any{"kept.localhost": up.port()},
	})

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "deletion was not logged", func() bool {
		return strings.Contains(p.errOut.String(), "config not reloaded")
	})

	if got := p.do(t, "kept.localhost", http.MethodGet, "/", nil, ""); got.status != 200 {
		t.Fatalf("deleting proxy.json broke routing: %d", got.status)
	}
}

func TestLastRapidEditWins(t *testing.T) {
	up := newUpstream(t)
	p, path := watchingProxy(t, map[string]any{"apps": map[string]any{}})

	writeConfig(t, path, map[string]any{
		"apps": map[string]any{"first.localhost": up.port()},
	})
	writeConfig(t, path, map[string]any{
		"apps": map[string]any{"second.localhost": up.port()},
	})

	waitFor(t, 2*time.Second, "the last edit was not applied", func() bool {
		return p.do(t, "second.localhost", http.MethodGet, "/", nil, "").status == 200
	})
	if got := p.do(t, "first.localhost", http.MethodGet, "/", nil, ""); got.status != 404 {
		t.Fatalf("the older edit is still routed: %d", got.status)
	}
}
