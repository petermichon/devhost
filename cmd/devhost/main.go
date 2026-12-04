// Command devhost runs the development proxy and, later, the phone tunnel.
package main

import (
	"fmt"
	"os"

	"devhost/internal/proxy"
	"devhost/internal/tunnel"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "proxy":
		os.Exit(proxy.Run())
	case "tunnel":
		os.Exit(tunnel.Run(os.Args[2:]))
	default:
		fmt.Fprintf(os.Stderr, "devhost: unknown command %q\n", os.Args[1])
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
