package e2e

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProxyProcessRoutes(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "upstream host=%s", r.Host)
	}))
	defer upstream.Close()

	port := freePort(t)
	startProxy(t, map[string]any{
		"port": port,
		"apps": map[string]any{"a.localhost": upstreamPort(t, upstream)},
	})

	status, body := httpGet(t, port, fmt.Sprintf("a.localhost:%d", port), "/")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !strings.Contains(body, fmt.Sprintf("host=a.localhost:%d", port)) {
		t.Errorf("body = %q", body)
	}
}

func TestProxyProcessPhoneRoute(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "phone app")
	}))
	defer upstream.Close()

	port := freePort(t)
	startProxy(t, map[string]any{
		"port":  port,
		"phone": upstreamPort(t, upstream),
		"apps":  map[string]any{},
	})

	for _, host := range []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("[::1]:%d", port)} {
		status, body := httpGet(t, port, host, "/")
		if status != http.StatusOK || body != "phone app" {
			t.Errorf("Host %q = %d %q, want 200 \"phone app\"", host, status, body)
		}
	}
}

func TestProxyProcessRejectsBusyPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	path := filepath.Join(t.TempDir(), "proxy.json")
	writeJSON(t, path, map[string]any{"port": port, "apps": map[string]any{}})

	code, output := runProxy(t, path)
	if code == 0 {
		t.Fatal("proxy started on a busy port")
	}
	if !strings.Contains(strings.ToLower(output), "address already in use") {
		t.Errorf("output = %q", output)
	}
}

func TestProxyProcessMissingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.json")

	code, output := runProxy(t, path)
	if code == 0 {
		t.Fatal("proxy started without a config file")
	}
	if !strings.Contains(strings.ToLower(output), "no such file") {
		t.Errorf("output = %q", output)
	}
}

func TestProxyProcessStopsCleanlyOnSIGTERM(t *testing.T) {
	port := freePort(t)
	p := startProxy(t, map[string]any{"port": port, "apps": map[string]any{}})

	if err := p.terminate(t); err != nil {
		t.Fatalf("exit after SIGTERM = %v, want 0", err)
	}
	waitFor(t, 2*time.Second, "listener was not released", func() bool {
		return !canConnect(port)
	})
}

func TestProxyProcessReloadsConfigFile(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "late")
	}))
	defer upstream.Close()

	port := freePort(t)
	p := startProxy(t, map[string]any{"port": port, "apps": map[string]any{}})

	if status, _ := httpGet(t, port, "late.localhost", "/"); status != http.StatusNotFound {
		t.Fatalf("before reload = %d, want 404", status)
	}

	writeJSON(t, p.path, map[string]any{
		"port": port,
		"apps": map[string]any{"late.localhost": upstreamPort(t, upstream)},
	})

	waitFor(t, 5*time.Second, "config was not reloaded:\n"+p.output.String(), func() bool {
		status, _ := httpGet(t, port, "late.localhost", "/")
		return status == http.StatusOK
	})
}

func TestProxyAliasWorks(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "alias")
	}))
	defer upstream.Close()

	link := filepath.Join(t.TempDir(), "oneport-proxy")
	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}

	port := freePort(t)
	p := startProxyCommand(t, link, nil, map[string]any{
		"port": port,
		"apps": map[string]any{"alias.localhost": upstreamPort(t, upstream)},
	})

	status, body := httpGet(t, port, "alias.localhost", "/")
	if status != http.StatusOK || body != "alias" {
		t.Errorf("alias proxy = %d %q", status, body)
	}
	if err := p.terminate(t); err != nil {
		t.Errorf("alias exit = %v, want 0", err)
	}
}

func TestUnknownCommand(t *testing.T) {
	cmd := exec.Command(binary, "bogus")
	output, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("unknown command exited 0")
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 2 {
		t.Fatalf("exit = %v, want 2", err)
	}
	if !strings.Contains(string(output), "unknown command") {
		t.Errorf("output = %q", output)
	}
}

func TestOneportTunnelAliasHelp(t *testing.T) {
	link := filepath.Join(t.TempDir(), "oneport-tunnel")
	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}

	output, err := exec.Command(link, "--help").CombinedOutput()
	if err != nil {
		t.Fatalf("alias --help: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "Usage: oneport tunnel") {
		t.Errorf("output = %q", output)
	}
}
