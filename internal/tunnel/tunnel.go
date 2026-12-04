// Package tunnel maps the proxy port onto a USB-connected Android phone.
package tunnel

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pxmr/oneport/internal/config"
)

const defaultPort = 9023

// adb is the slice of the Android platform tools this package needs.
type adb interface {
	devices(ctx context.Context) ([]string, error)
	reverseList(ctx context.Context, serial string) (string, error)
	reverse(ctx context.Context, serial, forward string) error
}

type execAdb struct{}

func (execAdb) devices(ctx context.Context) ([]string, error) {
	output, err := exec.CommandContext(ctx, "adb", "devices").Output()
	if err != nil {
		return nil, err
	}
	return parseDevices(string(output)), nil
}

func (execAdb) reverseList(ctx context.Context, serial string) (string, error) {
	output, err := exec.CommandContext(ctx, "adb", "-s", serial, "reverse", "--list").Output()
	return string(output), err
}

func (execAdb) reverse(ctx context.Context, serial, forward string) error {
	_, err := exec.CommandContext(ctx, "adb", "-s", serial, "reverse", forward, forward).Output()
	return err
}

// parseDevices keeps serials in the "device" state; unauthorized and offline
// entries are intentionally ignored.
func parseDevices(output string) []string {
	var serials []string
	for index, line := range strings.Split(output, "\n") {
		if index == 0 {
			continue // "List of devices attached"
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == "device" {
			serials = append(serials, fields[0])
		}
	}
	return serials
}

type tunnel struct {
	port       int
	serial     string
	adb        adb
	watchEvery time.Duration
	pollEvery  time.Duration
	out        io.Writer
	errOut     io.Writer
}

func newTunnel(port int, serial string) *tunnel {
	return &tunnel{
		port:       port,
		serial:     serial,
		adb:        execAdb{},
		watchEvery: 2 * time.Second,
		pollEvery:  time.Second,
		out:        os.Stdout,
		errOut:     os.Stderr,
	}
}

type pickResult struct {
	serial string
	notice string
	status int // 0 ready, 1 waiting, 2 configuration problem
}

// Run maps the proxy port onto a connected device and returns an exit code.
func Run(args []string) int {
	watch := false
	for _, arg := range args {
		switch arg {
		case "--watch":
			watch = true
		case "--once":
		case "-h", "--help":
			usage(os.Stdout)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "Unknown option: %s\n", arg)
			usage(os.Stderr)
			return 2
		}
	}

	port, err := resolvePort()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	if _, err := exec.LookPath("adb"); err != nil {
		fmt.Fprintln(os.Stderr, "adb is not installed. Install the Android platform tools first.")
		return 1
	}

	t := newTunnel(port, os.Getenv("ANDROID_SERIAL"))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if watch {
		return t.watch(ctx)
	}
	return t.once(ctx)
}

// resolvePort picks the proxy port: ONEPORT_PORT, then proxy.json, then the
// compiled default.
func resolvePort() (int, error) {
	if raw := os.Getenv("ONEPORT_PORT"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 65535 {
			return 0, fmt.Errorf("Invalid ONEPORT_PORT: %s", raw)
		}
		return value, nil
	}

	if cfg, err := config.Load(config.Path()); err == nil {
		return cfg.Port, nil
	}
	return defaultPort, nil
}

func usage(w io.Writer) {
	fmt.Fprint(w, `Usage: oneport tunnel [--watch]

  --watch     Re-apply the mapping whenever the phone reconnects.
  -h, --help  Show this message.
`)
}

func (t *tunnel) once(ctx context.Context) int {
	fmt.Fprintln(t.out, "[oneport-tunnel] waiting for a device...")

	for {
		result := t.pick(ctx)
		if ctx.Err() != nil {
			return 0
		}
		switch result.status {
		case 0:
			if err := t.apply(ctx, result.serial); err != nil {
				fmt.Fprintf(t.errOut, "[oneport-tunnel] %v\n", err)
				return 1
			}
			fmt.Fprintf(t.out, "[oneport-tunnel] open http://<app>.localhost:%d on the phone\n", t.port)
			return 0
		case 2:
			fmt.Fprintf(t.errOut, "[oneport-tunnel] %s\n", result.notice)
			return 1
		}

		select {
		case <-ctx.Done():
			return 0
		case <-time.After(t.pollEvery):
		}
	}
}

func (t *tunnel) watch(ctx context.Context) int {
	fmt.Fprintln(t.out, "[oneport-tunnel] watching for a device (Ctrl+C stops)")
	lastNotice := ""

	for {
		result := t.pick(ctx)
		if ctx.Err() != nil {
			return 0
		}

		switch result.status {
		case 0:
			if err := t.apply(ctx, result.serial); err == nil {
				lastNotice = ""
			} else if notice := err.Error(); notice != lastNotice {
				fmt.Fprintf(t.errOut, "[oneport-tunnel] %s\n", notice)
				lastNotice = notice
			}
		default:
			if result.notice != lastNotice {
				fmt.Fprintf(t.errOut, "[oneport-tunnel] %s\n", result.notice)
				lastNotice = result.notice
			}
		}

		select {
		case <-ctx.Done():
			return 0
		case <-time.After(t.watchEvery):
		}
	}
}

func (t *tunnel) pick(ctx context.Context) pickResult {
	devices, err := t.adb.devices(ctx)
	if err != nil {
		return pickResult{status: 2, notice: fmt.Sprintf("adb devices failed: %v", err)}
	}
	if len(devices) == 0 {
		return pickResult{status: 1, notice: "waiting for a device"}
	}

	if t.serial != "" {
		for _, serial := range devices {
			if serial == t.serial {
				return pickResult{serial: serial}
			}
		}
		return pickResult{
			status: 2,
			notice: fmt.Sprintf("ANDROID_SERIAL=%s is not connected (attached: %s)",
				t.serial, strings.Join(devices, " ")),
		}
	}

	if len(devices) > 1 {
		return pickResult{
			status: 2,
			notice: fmt.Sprintf("more than one device is connected; set ANDROID_SERIAL to choose one: %s",
				strings.Join(devices, " ")),
		}
	}

	return pickResult{serial: devices[0]}
}

func (t *tunnel) apply(ctx context.Context, serial string) error {
	forward := t.forward()

	if list, err := t.adb.reverseList(ctx, serial); err == nil &&
		strings.Contains(list, forward+" "+forward) {
		return nil
	}

	if err := t.adb.reverse(ctx, serial, forward); err != nil {
		return fmt.Errorf("could not map %s: %w", serial, err)
	}

	fmt.Fprintf(t.out, "[oneport-tunnel] %s mapped %s\n", serial, forward)
	return nil
}

func (t *tunnel) forward() string {
	return fmt.Sprintf("tcp:%d", t.port)
}
