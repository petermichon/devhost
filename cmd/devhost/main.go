// Command devhost runs the development proxy and, later, the phone tunnel.
package main

import (
	"fmt"
	"os"

	"devhost/internal/proxy"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	switch os.Args[1] {
	case "proxy":
		os.Exit(proxy.Run())
	default:
		fmt.Fprintf(os.Stderr, "devhost: unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: devhost <command>

commands:
  proxy   run the host-routing dev proxy
`)
}
