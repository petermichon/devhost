// Command devhost runs the development proxy and, later, the phone tunnel.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"devhost/internal/proxy"
	"devhost/internal/tunnel"
)

func main() {
	args := os.Args[1:]

	// Keep the old command names working as symlinks to this binary.
	switch filepath.Base(os.Args[0]) {
	case "dev-proxy":
		os.Exit(proxy.Run())
	case "dev-tunnel":
		os.Exit(tunnel.Run(args))
	}

	if len(args) < 1 {
		usage()
		os.Exit(2)
	}

	switch args[0] {
	case "proxy":
		os.Exit(proxy.Run())
	case "tunnel":
		os.Exit(tunnel.Run(args[1:]))
	default:
		fmt.Fprintf(os.Stderr, "devhost: unknown command %q\n", args[0])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: devhost <command>

commands:
  proxy    run the host-routing dev proxy
  tunnel   map the proxy port onto a USB-connected phone
`)
}
