package e2e

import (
	"strings"
	"testing"
	"time"
)

func TestTunnelMapsSingleDevice(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("SER123")

	code, output := runTunnel(t, box.env)

	if code != 0 {
		t.Fatalf("exit = %d\n%s", code, output)
	}
	if !strings.Contains(output, "mapped tcp:7357") {
		t.Errorf("output = %q", output)
	}
	if !strings.Contains(box.list("SER123"), "tcp:7357 tcp:7357") {
		t.Errorf("mapping = %q", box.list("SER123"))
	}
}

func TestTunnelHonoursAndroidSerial(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("AAA", "BBB")

	code, output := runTunnel(t, box.envWith(map[string]string{"ANDROID_SERIAL": "BBB"}))

	if code != 0 {
		t.Fatalf("exit = %d\n%s", code, output)
	}
	if !strings.Contains(box.list("BBB"), "tcp:7357") {
		t.Errorf("selected device was not mapped: %q", box.list("BBB"))
	}
	if box.list("AAA") != "" {
		t.Errorf("unselected device was mapped: %q", box.list("AAA"))
	}
}

func TestTunnelWatchMapsLateDevice(t *testing.T) {
	box := newAdbSandbox(t)
	p := startTunnel(t, box.env, "--watch")

	time.Sleep(800 * time.Millisecond)
	box.setDevices("LATE")

	waitFor(t, 8*time.Second, "late device was not mapped:\n"+p.output.String(), func() bool {
		return box.mapped("LATE")
	})
	if !p.running() {
		t.Fatalf("watcher exited:\n%s", p.output.String())
	}
}

func TestTunnelWatchStaysUpOnSeveralDevices(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("AAA", "BBB")
	p := startTunnel(t, box.env, "--watch")

	time.Sleep(4500 * time.Millisecond)

	if !p.running() {
		t.Fatalf("watcher exited with two devices:\n%s", p.output.String())
	}
	if hints := strings.Count(p.output.String(), "set ANDROID_SERIAL to choose one"); hints != 1 {
		t.Errorf("hint printed %d times, want once:\n%s", hints, p.output.String())
	}
}

func TestTunnelWatchStaysUpForMissingSerial(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("AAA")
	p := startTunnel(t, box.envWith(map[string]string{"ANDROID_SERIAL": "GONE"}), "--watch")

	time.Sleep(2500 * time.Millisecond)

	if !p.running() {
		t.Fatalf("watcher exited for a missing serial:\n%s", p.output.String())
	}
	if !strings.Contains(p.output.String(), "GONE") {
		t.Errorf("no notice about GONE:\n%s", p.output.String())
	}
}

func TestTunnelOneShotWaitsForDevice(t *testing.T) {
	box := newAdbSandbox(t)
	p := startTunnel(t, box.env)

	time.Sleep(600 * time.Millisecond)
	box.setDevices("ONESHOT")

	if code := p.exitCode(t); code != 0 {
		t.Fatalf("exit = %d\n%s", code, p.output.String())
	}
	if !strings.Contains(box.list("ONESHOT"), "tcp:7357") {
		t.Errorf("mapping = %q", box.list("ONESHOT"))
	}
}

func TestTunnelDoesNotRemapExistingMapping(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("SER")
	box.seed("SER", 7357)

	code, output := runTunnel(t, box.env)

	if code != 0 {
		t.Fatalf("exit = %d\n%s", code, output)
	}
	if got := strings.Count(box.list("SER"), "\n"); got != 1 {
		t.Errorf("mapping file has %d lines, want 1", got)
	}
	if strings.Contains(output, "mapped tcp:") {
		t.Errorf("reported a mapping that already existed:\n%s", output)
	}
}

func TestTunnelWatchReappliesLostMapping(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("A")
	p := startTunnel(t, box.env, "--watch")

	waitFor(t, 8*time.Second, "initial mapping never happened", func() bool {
		return box.mapped("A")
	})

	box.clear("A")
	waitFor(t, 8*time.Second, "mapping was not restored:\n"+p.output.String(), func() bool {
		return box.mapped("A")
	})
	if !p.running() {
		t.Fatalf("watcher exited:\n%s", p.output.String())
	}
}

func TestTunnelHonoursDevProxyPort(t *testing.T) {
	box := newAdbSandbox(t)
	box.setDevices("PORT")

	code, output := runTunnel(t, box.envWith(map[string]string{"DEV_PROXY_PORT": "4321"}))

	if code != 0 {
		t.Fatalf("exit = %d\n%s", code, output)
	}
	if !strings.Contains(box.list("PORT"), "tcp:4321 tcp:4321") {
		t.Errorf("mapping = %q", box.list("PORT"))
	}
}

func TestTunnelIgnoresUnreadyDevices(t *testing.T) {
	box := newAdbSandbox(t)
	box.setRawDevices("A\tunauthorized", "B\toffline")
	p := startTunnel(t, box.env, "--watch")

	time.Sleep(2500 * time.Millisecond)

	if !p.running() {
		t.Fatalf("watcher exited:\n%s", p.output.String())
	}
	if !strings.Contains(p.output.String(), "waiting for a device") {
		t.Errorf("output = %q", p.output.String())
	}
	if box.mapped("A") || box.mapped("B") {
		t.Error("mapped a device that is not ready")
	}
}

func TestTunnelHelp(t *testing.T) {
	box := newAdbSandbox(t)

	code, output := runTunnel(t, box.env, "--help")

	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(output, "Usage: dev-tunnel") {
		t.Errorf("output = %q", output)
	}
}

func TestTunnelRejectsUnknownOption(t *testing.T) {
	box := newAdbSandbox(t)

	code, output := runTunnel(t, box.env, "--bogus")

	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(output, "Unknown option") {
		t.Errorf("output = %q", output)
	}
}

func TestTunnelExplainsMissingAdb(t *testing.T) {
	code, output := runTunnel(t, map[string]string{
		"PATH":           t.TempDir(),
		"DEV_PROXY_PORT": "7357",
	})

	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(output, "adb is not installed") {
		t.Errorf("output = %q", output)
	}
}
