// Package proxy implements the host-routing development proxy.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pxmr/oneport/internal/config"
)

var loopback = map[string]bool{
	"127.0.0.1": true,
	"localhost": true,
	"::1":       true,
	"0.0.0.0":   true,
}

type state struct {
	mu        sync.RWMutex
	cfg       *config.Config
	listening int
	out       io.Writer
	errOut    io.Writer
}

func newState(cfg *config.Config, listening int, out, errOut io.Writer) *state {
	return &state{cfg: cfg, listening: listening, out: out, errOut: errOut}
}

func (s *state) logf(format string, args ...any) {
	fmt.Fprintf(s.out, format, args...)
}

func (s *state) errorf(format string, args ...any) {
	fmt.Fprintf(s.errOut, format, args...)
}

func (s *state) listeningPort() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listening
}

type handler struct {
	state     *state
	transport http.RoundTripper
}

// Run starts the proxy and blocks until the process is signalled.
func Run() int {
	path := os.Getenv("ONEPORT_CONFIG")
	if path == "" {
		path = defaultConfigPath()
	}

	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[oneport-proxy] %v\n", err)
		return 1
	}

	s := newState(cfg, cfg.Port, os.Stdout, os.Stderr)

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // Never route loopback through HTTP_PROXY.
	h := &handler{state: s, transport: transport}

	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.listening))
	if err != nil {
		fmt.Fprintf(os.Stderr, "[oneport-proxy] %v\n", err)
		return 1
	}

	server := &http.Server{Handler: h}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
		}
	}()

	go newConfigWatcher(path).watch(ctx, s, time.Second)

	s.logf("[oneport-proxy] http://127.0.0.1:%d\n%s\n", s.listening, s.describe())

	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "[oneport-proxy] %v\n", err)
		return 1
	}

	return 0
}

func defaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "proxy.json"
	}
	return filepath.Join(home, ".config", "oneport", "proxy.json")
}

func (s *state) route(hostHeader string) (int, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	host := hostOnly(hostHeader)
	if port, ok := s.cfg.Apps[host]; ok {
		return port, true
	}
	if s.cfg.Phone != nil && loopback[host] {
		return *s.cfg.Phone, true
	}
	return 0, false
}

// hostOnly strips the port from a Host header, including bracketed IPv6.
func hostOnly(header string) string {
	host := strings.ToLower(strings.TrimSpace(header))
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end != -1 {
			return host[1:end]
		}
	}
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return host
}

func (s *state) describe() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	hosts := make([]string, 0, len(s.cfg.Apps))
	for host := range s.cfg.Apps {
		hosts = append(hosts, host)
	}
	sort.Strings(hosts)

	var b strings.Builder
	for _, host := range hosts {
		fmt.Fprintf(&b, "  http://%s:%d  ->  127.0.0.1:%d\n", host, s.listening, s.cfg.Apps[host])
	}
	if s.cfg.Phone != nil {
		fmt.Fprintf(&b, "  http://127.0.0.1:%d (phone)  ->  127.0.0.1:%d\n", s.listening, *s.cfg.Phone)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	target, ok := h.state.route(r.Host)
	if !ok {
		// An unknown host that asks for an upgrade has nothing to tunnel to.
		if r.Header.Get("Upgrade") != "" {
			if hijacker, ok := w.(http.Hijacker); ok {
				if conn, _, err := hijacker.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, "No app for %s\n\nKnown hosts:\n%s\n", r.Host, h.state.describe())
		return
	}

	h.reverse(target).ServeHTTP(w, r)
}

func (h *handler) reverse(target int) http.Handler {
	upstream := fmt.Sprintf("127.0.0.1:%d", target)

	return &httputil.ReverseProxy{
		Transport: h.transport,
		ErrorLog:  log.New(h.state.errOut, "[oneport-proxy] ", 0),
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = upstream
			// Keep the inbound Host: upstream dev servers route by it.
			pr.Out.Host = pr.In.Host
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w,
				"Upstream 127.0.0.1:%d failed: %v\n"+
					"Is the dev server running, bound to 127.0.0.1 (not just ::1)?\n",
				target, err)
		},
	}
}

// configWatcher polls a config file and reloads it on change.
type configWatcher struct {
	path    string
	last    time.Time
	size    int64
	missing bool
}

func newConfigWatcher(path string) *configWatcher {
	w := &configWatcher{path: path}
	if info, err := os.Stat(path); err == nil {
		w.last, w.size = info.ModTime(), info.Size()
	} else {
		w.missing = true
	}
	return w
}

func (w *configWatcher) watch(ctx context.Context, s *state, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		info, err := os.Stat(w.path)
		if err != nil {
			if !w.missing {
				w.missing = true
				s.reload(w.path)
			}
			continue
		}
		if w.missing || !info.ModTime().Equal(w.last) || info.Size() != w.size {
			w.missing = false
			w.last, w.size = info.ModTime(), info.Size()
			s.reload(w.path)
		}
	}
}

func (s *state) reload(path string) {
	next, err := config.Load(path)
	if err != nil {
		s.errorf("[oneport-proxy] config not reloaded: %v\n", err)
		return
	}

	s.mu.Lock()
	listening := s.listening
	s.cfg = next
	s.mu.Unlock()

	if next.Port != listening {
		s.errorf(
			"[oneport-proxy] \"port\" is %d, but the proxy is listening on %d; restart oneport-proxy to change it\n",
			next.Port, listening)
	}

	s.logf("[oneport-proxy] reloaded\n%s\n", s.describe())
}
