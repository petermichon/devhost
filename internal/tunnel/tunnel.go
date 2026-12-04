// Package tunnel maps the proxy port onto a USB-connected Android phone.
package tunnel

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const defaultPort = 7357

type tunnel struct {
	port   int
	serial string // value of ANDROID_SERIAL, possibly empty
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

	port := defaultPort
	if raw := os.Getenv("DEV_PROXY_PORT"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 65535 {
			fmt.Fprintf(os.Stderr, "Invalid DEV_PROXY_PORT: %s\n", raw)
			return 2
		}
		port = value
	}

	if _, err := exec.LookPath("adb"); err != nil {
		fmt.Fprintln(os.Stderr, "adb is not installed. Install the Android platform tools first.")
		return 1
	}

	t := &tunnel{port: port, serial: os.Getenv("ANDROID_SERIAL")}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if watch {
		return t.watch(ctx)
	}
	return t.once(ctx)
}

func usage(w *os.File) {
	fmt.Fprint(w, `Usage: dev-tunnel [--watch]

  --watch     Re-apply the mapping whenever the phone reconnects.
  -h, --help  Show this message.
`)
}

func (t *tunnel) once(ctx context.Context) int {
	fmt.Println("[dev-tunnel] waiting for a device...")

	for {
		result := t.pick(ctx)
		if ctx.Err() != nil {
			return 0
		}
		switch result.status {
		case 0:
			if err := t.apply(ctx, result.serial); err != nil {
				fmt.Fprintf(os.Stderr, "[dev-tunnel] %v\n", err)
				return 1
			}
			fmt.Printf("[dev-tunnel] open http://unrom.localhost:%d on the phone\n", t.port)
			return 0
		case 2:
			fmt.Fprintf(os.Stderr, "[dev-tunnel] %s\n", result.notice)
			return 1
		}

		select {
		case <-ctx.Done():
			return 0
		case <-time.After(time.Second):
		}
	}
}

func (t *tunnel) watch(ctx context.Context) int {
	fmt.Println("[dev-tunnel] watching for a device (Ctrl+C stops)")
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
				fmt.Fprintf(os.Stderr, "[dev-tunnel] %s\n", notice)
				lastNotice = notice
			}
		default:
			if result.notice != lastNotice {
				fmt.Fprintf(os.Stderr, "[dev-tunnel] %s\n", result.notice)
				lastNotice = result.notice
			}
		}

		select {
		case <-ctx.Done():
			return 0
		case <-time.After(2 * time.Second):
		}
	}
}

func (t *tunnel) pick(ctx context.Context) pickResult {
	devices, err := t.devices(ctx)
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

// devices lists serials that are in the "device" state; unauthorized and
// offline entries are intentionally ignored.
func (t *tunnel) devices(ctx context.Context) ([]string, error) {
	output, err := exec.CommandContext(ctx, "adb", "devices").Output()
	if err != nil {
		return nil, err
	}

	var serials []string
	for index, line := range strings.Split(string(output), "\n") {
		if index == 0 {
			continue // "List of devices attached"
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == "device" {
			serials = append(serials, fields[0])
		}
	}
	return serials, nil
}

func (t *tunnel) mapped(ctx context.Context, serial string) bool {
	output, err := exec.CommandContext(ctx, "adb", "-s", serial, "reverse", "--list").Output()
	if err != nil {
		return false
	}
	forward := t.forward()
	return strings.Contains(string(output), forward+" "+forward)
}

func (t *tunnel) apply(ctx context.Context, serial string) error {
	if t.mapped(ctx, serial) {
		return nil
	}

	forward := t.forward()
	_, err := exec.CommandContext(ctx, "adb", "-s", serial, "reverse", forward, forward).Output()
	if err != nil {
		return fmt.Errorf("could not map %s: %w", serial, err)
	}

	fmt.Printf("[dev-tunnel] %s mapped %s\n", serial, forward)
	return nil
}

func (t *tunnel) forward() string {
	return fmt.Sprintf("tcp:%d", t.port)
}
