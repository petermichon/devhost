package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

func runInstall(t *testing.T, home string, enable bool, extraPath string, env map[string]string) (int, string) {
	t.Helper()

	root := repoRoot(t)
	args := []string{filepath.Join(root, "install.sh")}
	if enable {
		args = append(args, "--enable")
	}

	cmd := exec.Command("bash", args...)
	overrides := map[string]string{
		"HOME":    home,
		"GOCACHE": filepath.Join(os.TempDir(), "oneport-go-cache"),
	}
	if extraPath != "" {
		overrides["PATH"] = extraPath + ":" + os.Getenv("PATH")
	}
	for key, value := range env {
		overrides[key] = value
	}
	cmd.Env = withEnv(os.Environ(), overrides)

	output, err := cmd.CombinedOutput()
	if err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("install.sh: %v\n%s", err, output)
		}
		return exit.ExitCode(), string(output)
	}
	return 0, string(output)
}

func evalSymlinks(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("resolving %s: %v", path, err)
	}
	return resolved
}

func TestInstallBuildsAndSymlinks(t *testing.T) {
	home := t.TempDir()

	code, output := runInstall(t, home, false, "", nil)
	if code != 0 {
		t.Fatalf("exit = %d\n%s", code, output)
	}

	binaryPath := filepath.Join(home, ".local", "bin", "oneport")
	info, err := os.Stat(binaryPath)
	if err != nil {
		t.Fatalf("binary was not built: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Error("binary is not executable")
	}

	configPath := filepath.Join(home, ".config", "oneport", "proxy.json")
	if _, err := os.Stat(configPath); err != nil {
		t.Errorf("install did not seed proxy.json: %v", err)
	}

	if got, want := evalSymlinks(t, filepath.Join(home, ".config", "oneport")), repoRoot(t); got != want {
		t.Errorf(".config/oneport -> %s, want %s", got, want)
	}
	for _, alias := range []string{"oneport-proxy", "oneport-tunnel"} {
		if got := evalSymlinks(t, filepath.Join(home, ".local", "bin", alias)); got != binaryPath {
			t.Errorf("%s -> %s, want %s", alias, got, binaryPath)
		}
	}
	if got, want := evalSymlinks(t, filepath.Join(home, ".config", "systemd", "user", "oneport-proxy.service")),
		filepath.Join(repoRoot(t), "systemd", "oneport-proxy.service"); got != want {
		t.Errorf("unit -> %s, want %s", got, want)
	}

	if code, output := runInstall(t, home, false, "", nil); code != 0 {
		t.Fatalf("second install exited %d\n%s", code, output)
	}
	if got, want := evalSymlinks(t, filepath.Join(home, ".config", "oneport")), repoRoot(t); got != want {
		t.Errorf("second install .config/oneport -> %s, want %s", got, want)
	}
}

func TestInstallRefusesRealConfigDir(t *testing.T) {
	home := t.TempDir()
	configDir := filepath.Join(home, ".config", "oneport")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(configDir, "keep.txt")
	if err := os.WriteFile(keep, []byte("do not touch"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, output := runInstall(t, home, false, "", nil)

	if code != 1 {
		t.Fatalf("exit = %d, want 1\n%s", code, output)
	}
	if !strings.Contains(output, "Refusing to replace") {
		t.Errorf("output = %q", output)
	}
	data, err := os.ReadFile(keep)
	if err != nil || string(data) != "do not touch" {
		t.Errorf("config dir was modified: %q, %v", data, err)
	}
}

func TestInstallEnableCallsSystemctl(t *testing.T) {
	home := t.TempDir()
	binDir := t.TempDir()
	log := filepath.Join(home, "systemctl.log")

	systemctl := filepath.Join(binDir, "systemctl")
	script := "#!/usr/bin/env bash\nprintf \"%s\\n\" \"$*\" >> \"$FAKE_SYSTEMCTL_LOG\"\nexit 0\n"
	if err := os.WriteFile(systemctl, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	oldBinDir := filepath.Join(home, ".local", "bin")
	oldUnitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(oldBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(oldUnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldBinary := filepath.Join(oldBinDir, "devhost")
	if err := os.WriteFile(oldBinary, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"dev-proxy", "dev-tunnel"} {
		if err := os.Symlink(oldBinary, filepath.Join(oldBinDir, alias)); err != nil {
			t.Fatal(err)
		}
	}
	for _, unit := range []string{"dev-proxy.service", "dev-tunnel.service"} {
		if err := os.Symlink(oldBinary, filepath.Join(oldUnitDir, unit)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(repoRoot(t), filepath.Join(home, ".config", "dev")); err != nil {
		t.Fatal(err)
	}

	code, output := runInstall(t, home, true, binDir, map[string]string{
		"FAKE_SYSTEMCTL_LOG": log,
	})
	if code != 0 {
		t.Fatalf("exit = %d\n%s", code, output)
	}

	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("systemctl was not called: %v", err)
	}
	calls := string(data)
	if !strings.Contains(calls, "--user daemon-reload") {
		t.Errorf("calls = %q", calls)
	}
	if !strings.Contains(calls, "--user enable --now oneport-proxy.service oneport-tunnel.service") {
		t.Errorf("calls = %q", calls)
	}
	if !strings.Contains(calls, "--user disable --now dev-proxy.service dev-tunnel.service") {
		t.Errorf("migration did not stop the old units: %q", calls)
	}

	for _, path := range []string{
		oldBinary,
		filepath.Join(oldBinDir, "dev-proxy"),
		filepath.Join(oldBinDir, "dev-tunnel"),
		filepath.Join(oldUnitDir, "dev-proxy.service"),
		filepath.Join(oldUnitDir, "dev-tunnel.service"),
		filepath.Join(home, ".config", "dev"),
	} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s was not removed", path)
		}
	}
}

func TestSystemdUnitsVerify(t *testing.T) {
	if _, err := exec.LookPath("systemd-analyze"); err != nil {
		t.Skip("systemd-analyze is not installed")
	}

	dir := t.TempDir()
	root := repoRoot(t)
	var units []string

	for _, name := range []string{"oneport-proxy.service", "oneport-tunnel.service"} {
		data, err := os.ReadFile(filepath.Join(root, "systemd", name))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(data), "%h/.local/bin/oneport", binary)
		copy := filepath.Join(dir, name)
		if err := os.WriteFile(copy, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		units = append(units, copy)
	}

	cmd := exec.Command("systemd-analyze", append([]string{"verify"}, units...)...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("systemd-analyze verify: %v\n%s", err, output)
	}
}
