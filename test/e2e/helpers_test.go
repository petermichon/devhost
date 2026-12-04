// Package e2e exercises the built binary the way a user does: real processes,
// a real config file, and a fake adb on PATH.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "devhost-e2e-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "devhost")

	build := exec.Command("go", "build", "-trimpath", "-o", binary, "./cmd/devhost")
	build.Dir = filepath.Join("..", "..")
	if output, err := build.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building devhost: %v\n%s", err, output)
		_ = os.RemoveAll(dir)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// --- generic helpers -----------------------------------------------------

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func withEnv(base []string, overrides map[string]string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key := entry
		if index := strings.IndexByte(entry, '='); index >= 0 {
			key = entry[:index]
		}
		if _, replaced := overrides[key]; replaced {
			continue
		}
		out = append(out, entry)
	}
	for key, value := range overrides {
		out = append(out, key+"="+value)
	}
	return out
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

func canConnect(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 100*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func waitFor(t *testing.T, timeout time.Duration, message string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", message)
}

func writeJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func httpGet(t *testing.T, port int, host, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host

	client := &http.Client{
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		Timeout:   2 * time.Second,
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(body)
}

func upstreamPort(t *testing.T, server *httptest.Server) int {
	t.Helper()
	return server.Listener.Addr().(*net.TCPAddr).Port
}

// --- proxy process -------------------------------------------------------

type proxyProcess struct {
	cmd    *exec.Cmd
	port   int
	path   string
	output *syncBuffer
	done   chan error
}

func startProxy(t *testing.T, config map[string]any) *proxyProcess {
	t.Helper()
	return startProxyCommand(t, binary, []string{"proxy"}, config)
}

func startProxyCommand(t *testing.T, command string, args []string, config map[string]any) *proxyProcess {
	t.Helper()

	port, ok := config["port"].(int)
	if !ok {
		t.Fatal("test config needs an int port")
	}
	path := filepath.Join(t.TempDir(), "proxy.json")
	writeJSON(t, path, config)

	cmd := exec.Command(command, args...)
	cmd.Env = withEnv(os.Environ(), map[string]string{"DEV_PROXY_CONFIG": path})
	output := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	p := &proxyProcess{cmd: cmd, port: port, path: path, output: output, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() { p.stop() })

	waitFor(t, 5*time.Second, "proxy did not listen:\n"+output.String(), func() bool {
		return canConnect(port)
	})
	return p
}

func (p *proxyProcess) stop() {
	if p.done == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	p.done = nil
}

// terminate sends SIGTERM and returns the exit error (nil on a clean exit).
func (p *proxyProcess) terminate(t *testing.T) error {
	t.Helper()
	if p.done == nil {
		t.Fatal("process already stopped")
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	var err error
	select {
	case err = <-p.done:
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		err = <-p.done
	}
	p.done = nil
	return err
}

func runProxy(t *testing.T, configPath string) (int, string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, "proxy")
	cmd.Env = withEnv(os.Environ(), map[string]string{"DEV_PROXY_CONFIG": configPath})
	output, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("running proxy: %v\n%s", err, output)
		}
		return exit.ExitCode(), string(output)
	}
	return 0, string(output)
}

// --- tunnel process ------------------------------------------------------

type tunnelProcess struct {
	cmd    *exec.Cmd
	output *syncBuffer
	done   chan error
}

func startTunnel(t *testing.T, env map[string]string, args ...string) *tunnelProcess {
	t.Helper()

	cmd := exec.Command(binary, append([]string{"tunnel"}, args...)...)
	cmd.Env = withEnv(os.Environ(), env)
	output := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	p := &tunnelProcess{cmd: cmd, output: output, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() { p.stop() })
	return p
}

func (p *tunnelProcess) stop() {
	if p.done == nil {
		return
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(3 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	p.done = nil
}

func (p *tunnelProcess) running() bool {
	if p.done == nil {
		return false
	}
	select {
	case <-p.done:
		p.done = nil
		return false
	default:
		return true
	}
}

func (p *tunnelProcess) exitCode(t *testing.T) int {
	t.Helper()
	if p.done == nil {
		t.Fatal("process already stopped")
	}
	select {
	case err := <-p.done:
		p.done = nil
		if err == nil {
			return 0
		}
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		t.Fatalf("waiting for tunnel: %v", err)
	case <-time.After(10 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		p.done = nil
		t.Fatal("tunnel did not exit")
	}
	return -1
}

func runTunnel(t *testing.T, env map[string]string, args ...string) (int, string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binary, append([]string{"tunnel"}, args...)...)
	cmd.Env = withEnv(os.Environ(), env)
	output, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("running tunnel: %v\n%s", err, output)
		}
		return exit.ExitCode(), string(output)
	}
	return 0, string(output)
}

// --- fake adb ------------------------------------------------------------

const adbShim = `#!/usr/bin/env bash
set -u
state="${FAKE_ADB_STATE:?}"
if [[ "${1:-}" == "devices" ]]; then
  echo "List of devices attached"
  cat "$state/devices" 2>/dev/null || true
  exit 0
fi
if [[ "${1:-}" == "-s" ]]; then
  serial="$2"
  shift 2
  if [[ "${1:-}" == "reverse" ]]; then
    if [[ "${2:-}" == "--list" ]]; then
      cat "$state/list-$serial" 2>/dev/null || true
    else
      port="${2#tcp:}"
      echo "$serial tcp:${port} tcp:${port}" >> "$state/list-$serial"
    fi
    exit 0
  fi
fi
echo "fake adb: unsupported args: $*" >&2
exit 1
`

type adbSandbox struct {
	stateDir string
	env      map[string]string
}

func newAdbSandbox(t *testing.T) *adbSandbox {
	t.Helper()

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	stateDir := filepath.Join(dir, "state")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "adb"), []byte(adbShim), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "devices"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	return &adbSandbox{
		stateDir: stateDir,
		env: map[string]string{
			"PATH":           binDir + ":" + os.Getenv("PATH"),
			"FAKE_ADB_STATE": stateDir,
			"DEV_PROXY_PORT": "7357",
		},
	}
}

func (s *adbSandbox) envWith(extra map[string]string) map[string]string {
	merged := make(map[string]string, len(s.env)+len(extra))
	for key, value := range s.env {
		merged[key] = value
	}
	for key, value := range extra {
		merged[key] = value
	}
	return merged
}

func (s *adbSandbox) setDevices(serials ...string) {
	s.setRawDevices(mapLines(serials, "device")...)
}

func (s *adbSandbox) setRawDevices(lines ...string) {
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(filepath.Join(s.stateDir, "devices"), []byte(content), 0o644); err != nil {
		panic(err)
	}
}

func mapLines(serials []string, state string) []string {
	lines := make([]string, len(serials))
	for index, serial := range serials {
		lines[index] = serial + "\t" + state
	}
	return lines
}

func (s *adbSandbox) listPath(serial string) string {
	return filepath.Join(s.stateDir, "list-"+serial)
}

func (s *adbSandbox) list(serial string) string {
	data, err := os.ReadFile(s.listPath(serial))
	if err != nil {
		return ""
	}
	return string(data)
}

func (s *adbSandbox) mapped(serial string) bool {
	_, err := os.Stat(s.listPath(serial))
	return err == nil
}

func (s *adbSandbox) seed(serial string, port int) {
	line := fmt.Sprintf("%s tcp:%d tcp:%d\n", serial, port, port)
	if err := os.WriteFile(s.listPath(serial), []byte(line), 0o644); err != nil {
		panic(err)
	}
}

func (s *adbSandbox) clear(serial string) {
	_ = os.Remove(s.listPath(serial))
}
