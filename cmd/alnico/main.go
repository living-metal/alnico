// Command alnico exposes build information for the provider sync CLI.
package main

import (
	"fmt"
	"io"
	"os"
)

var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: alnico [help|version]"
	var err error
	switch {
	case len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h"):
		_, err = fmt.Fprintln(stdout, usage)
	case len(args) == 1 && (args[0] == "version" || args[0] == "--version"):
		_, err = fmt.Fprintf(stdout, "alnico %s (%s)\n", version, commit)
	default:
		// Arguments may contain credentials or opaque provider cursors.
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		return 1
	}
	return 0
}
