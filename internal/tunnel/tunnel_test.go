package tunnel

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAdb struct {
	mu           sync.Mutex
	devicesList  []string
	devicesErr   error
	devicesCalls int
	onDevices    func(call int) ([]string, error)
	lists        map[string]string
	reversed     []string
	reverseErr   error
}

func newFakeAdb() *fakeAdb {
	return &fakeAdb{lists: map[string]string{}}
}

func (f *fakeAdb) devices(context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devicesCalls++
	if f.onDevices != nil {
		return f.onDevices(f.devicesCalls)
	}
	return append([]string(nil), f.devicesList...), f.devicesErr
}

func (f *fakeAdb) reverseList(_ context.Context, serial string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists[serial], nil
}

func (f *fakeAdb) reverse(_ context.Context, serial, forward string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reverseErr != nil {
		return f.reverseErr
	}
	f.reversed = append(f.reversed, serial+" "+forward)
	f.lists[serial] += serial + " " + forward + " " + forward + "\n"
	return nil
}

func (f *fakeAdb) setDevices(devices ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.devicesList = devices
}

func (f *fakeAdb) reversedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reversed...)
}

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

func newTestTunnel(fake *fakeAdb, port int, serial string) (*tunnel, *lockedBuffer, *lockedBuffer) {
	out := &lockedBuffer{}
	errOut := &lockedBuffer{}
	t := newTunnel(port, serial)
	t.adb = fake
	t.pollEvery = time.Millisecond
	t.watchEvery = time.Millisecond
	t.out = out
	t.errOut = errOut
	return t, out, errOut
}

func waitFor(t *testing.T, timeout time.Duration, message string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out: %s", message)
}

func TestParseDevices(t *testing.T) {
	output := "List of devices attached\n" +
		"SER123\tdevice\n" +
		"OFFLINE\toffline\n" +
		"UNAUTH\tunauthorized\n" +
		"OTHER\tdevice\n" +
		"\n"

	got := parseDevices(output)
	if len(got) != 2 || got[0] != "SER123" || got[1] != "OTHER" {
		t.Fatalf("parseDevices = %v, want [SER123 OTHER]", got)
	}

	if got := parseDevices("List of devices attached\n"); len(got) != 0 {
		t.Errorf("no devices = %v, want empty", got)
	}
}

func TestPick(t *testing.T) {
	cases := []struct {
		name       string
		devices    []string
		devicesErr error
		serial     string
		status     int
		wantSerial string
		wantNotice string
	}{
		{name: "waiting", status: 1, wantNotice: "waiting for a device"},
		{name: "one device", devices: []string{"A"}, status: 0, wantSerial: "A"},
		{
			name: "several devices", devices: []string{"A", "B"}, status: 2,
			wantNotice: "set ANDROID_SERIAL to choose one",
		},
		{
			name: "selected device", devices: []string{"A", "B"}, serial: "B",
			status: 0, wantSerial: "B",
		},
		{
			name: "missing selected device", devices: []string{"A"}, serial: "GONE",
			status: 2, wantNotice: "ANDROID_SERIAL=GONE is not connected",
		},
		{
			name: "adb failure", devicesErr: context.DeadlineExceeded,
			status: 2, wantNotice: "adb devices failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeAdb()
			fake.setDevices(tc.devices...)
			fake.devicesErr = tc.devicesErr
			tun, _, _ := newTestTunnel(fake, 7357, tc.serial)

			result := tun.pick(context.Background())
			if result.status != tc.status {
				t.Errorf("status = %d, want %d", result.status, tc.status)
			}
			if result.serial != tc.wantSerial {
				t.Errorf("serial = %q, want %q", result.serial, tc.wantSerial)
			}
			if tc.wantNotice != "" && !strings.Contains(result.notice, tc.wantNotice) {
				t.Errorf("notice = %q, want it to contain %q", result.notice, tc.wantNotice)
			}
		})
	}
}

func TestApplySkipsExistingMapping(t *testing.T) {
	fake := newFakeAdb()
	fake.lists["SER"] = "SER tcp:7357 tcp:7357\n"
	tun, out, _ := newTestTunnel(fake, 7357, "")

	if err := tun.apply(context.Background(), "SER"); err != nil {
		t.Fatal(err)
	}
	if calls := fake.reversedCalls(); len(calls) != 0 {
		t.Errorf("reverse was called for an existing mapping: %v", calls)
	}
	if out.String() != "" {
		t.Errorf("unexpected output: %q", out.String())
	}
}

func TestApplyMapsAndReports(t *testing.T) {
	fake := newFakeAdb()
	tun, out, _ := newTestTunnel(fake, 7357, "")

	if err := tun.apply(context.Background(), "SER"); err != nil {
		t.Fatal(err)
	}
	calls := fake.reversedCalls()
	if len(calls) != 1 || calls[0] != "SER tcp:7357" {
		t.Errorf("reverse calls = %v", calls)
	}
	if !strings.Contains(out.String(), "SER mapped tcp:7357") {
		t.Errorf("output = %q", out.String())
	}
}

func TestApplyReportsFailure(t *testing.T) {
	fake := newFakeAdb()
	fake.reverseErr = context.DeadlineExceeded
	tun, _, _ := newTestTunnel(fake, 7357, "")

	err := tun.apply(context.Background(), "SER")
	if err == nil || !strings.Contains(err.Error(), "could not map SER") {
		t.Fatalf("error = %v", err)
	}
}

func TestOnceWaitsForADevice(t *testing.T) {
	fake := newFakeAdb()
	fake.onDevices = func(call int) ([]string, error) {
		if call == 1 {
			return nil, nil
		}
		return []string{"SER"}, nil
	}
	tun, out, _ := newTestTunnel(fake, 7357, "")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if code := tun.once(ctx); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "SER mapped tcp:7357") ||
		!strings.Contains(out.String(), "open http://<app>.localhost:7357") {
		t.Errorf("output = %q", out.String())
	}
}

func TestOnceRejectsSeveralDevices(t *testing.T) {
	fake := newFakeAdb()
	fake.setDevices("A", "B")
	tun, _, errOut := newTestTunnel(fake, 7357, "")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if code := tun.once(ctx); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "set ANDROID_SERIAL") {
		t.Errorf("stderr = %q", errOut.String())
	}
	if calls := fake.reversedCalls(); len(calls) != 0 {
		t.Errorf("mapped a device despite the ambiguity: %v", calls)
	}
}

func TestOnceHonoursAndroidSerial(t *testing.T) {
	fake := newFakeAdb()
	fake.setDevices("A", "B")
	tun, _, _ := newTestTunnel(fake, 7357, "B")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if code := tun.once(ctx); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	calls := fake.reversedCalls()
	if len(calls) != 1 || calls[0] != "B tcp:7357" {
		t.Errorf("reverse calls = %v", calls)
	}
}

func TestWatchDedupesNoticesAndKeepsRunning(t *testing.T) {
	fake := newFakeAdb()
	fake.setDevices("A", "B")
	tun, _, errOut := newTestTunnel(fake, 7357, "")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- tun.watch(ctx) }()

	waitFor(t, 2*time.Second, "the multi-device notice never appeared", func() bool {
		return strings.Contains(errOut.String(), "set ANDROID_SERIAL")
	})
	time.Sleep(10 * time.Millisecond) // several watch ticks
	if got := strings.Count(errOut.String(), "set ANDROID_SERIAL"); got != 1 {
		t.Errorf("notice printed %d times, want once", got)
	}

	fake.setDevices("A")
	waitFor(t, 2*time.Second, "the device was never mapped", func() bool {
		return len(fake.reversedCalls()) == 1
	})

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("watch exit = %d, want 0", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not stop on cancellation")
	}
}

func TestWatchReappliesLostMapping(t *testing.T) {
	fake := newFakeAdb()
	fake.setDevices("A")
	fake.lists["A"] = "A tcp:7357 tcp:7357\n"
	tun, _, _ := newTestTunnel(fake, 7357, "")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- tun.watch(ctx) }()

	time.Sleep(10 * time.Millisecond)
	if calls := fake.reversedCalls(); len(calls) != 0 {
		t.Fatalf("re-mapped an existing mapping: %v", calls)
	}

	fake.mu.Lock()
	fake.lists["A"] = ""
	fake.mu.Unlock()

	waitFor(t, 2*time.Second, "the mapping was not restored", func() bool {
		return len(fake.reversedCalls()) == 1
	})

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not stop on cancellation")
	}
}

func TestWatchWaitsForMissingSerial(t *testing.T) {
	fake := newFakeAdb()
	fake.setDevices("A")
	tun, _, errOut := newTestTunnel(fake, 7357, "GONE")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- tun.watch(ctx) }()

	waitFor(t, 2*time.Second, "the missing serial notice never appeared", func() bool {
		return strings.Contains(errOut.String(), "GONE")
	})
	time.Sleep(10 * time.Millisecond)
	if got := strings.Count(errOut.String(), "GONE"); got != 1 {
		t.Errorf("notice printed %d times, want once", got)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not stop on cancellation")
	}
}

func TestResolvePort(t *testing.T) {
	t.Run("env wins", func(t *testing.T) {
		t.Setenv("ONEPORT_PORT", "4321")
		t.Setenv("ONEPORT_CONFIG", filepath.Join(t.TempDir(), "missing.json"))

		port, err := resolvePort()
		if err != nil || port != 4321 {
			t.Fatalf("resolvePort = (%d, %v), want (4321, nil)", port, err)
		}
	})

	t.Run("config", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "proxy.json")
		if err := os.WriteFile(path, []byte(`{"port":5123}`), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ONEPORT_CONFIG", path)
		t.Setenv("ONEPORT_PORT", "")

		port, err := resolvePort()
		if err != nil || port != 5123 {
			t.Fatalf("resolvePort = (%d, %v), want (5123, nil)", port, err)
		}
	})

	t.Run("fallback", func(t *testing.T) {
		t.Setenv("ONEPORT_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
		t.Setenv("ONEPORT_PORT", "")

		port, err := resolvePort()
		if err != nil || port != defaultPort {
			t.Fatalf("resolvePort = (%d, %v), want (%d, nil)", port, err, defaultPort)
		}
	})

	t.Run("invalid env", func(t *testing.T) {
		t.Setenv("ONEPORT_PORT", "nope")

		if _, err := resolvePort(); err == nil {
			t.Fatal("expected an error")
		}
	})
}
