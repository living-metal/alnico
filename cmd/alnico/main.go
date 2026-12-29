// Command alnico previews, imports and exports synthetic refund observations.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	var err error
	switch {
	case len(args) > 0 && (args[0] == "sync" || args[0] == "export"):
		ctx := context.Background()
		if args[0] == "export" {
			err = exportCommand(ctx, args[1:], stdout)
		} else {
			err = syncCommand(ctx, args[1:], stdout)
		}
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) {
				err = errors.New("database transaction failed")
			}
			_, _ = fmt.Fprintln(stderr, err)
			if errors.Is(err, errPartial) {
				return 3
			}
			return 2
		}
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
