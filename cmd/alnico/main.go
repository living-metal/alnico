// Command alnico previews, imports and exports refund observations.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
	"github.com/living-metal/alnico/internal/syncer"
)

var (
	version = "dev"
	commit  = "unknown"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// exitCode is a public contract. docs/reference.md defines each value.
func exitCode(err error) int {
	is := func(targets ...error) bool {
		for _, target := range targets {
			if errors.Is(err, target) {
				return true
			}
		}
		return false
	}
	switch {
	case is(errPartial):
		return 3
	case is(syncer.ErrStale, provider.ErrCursor):
		return 4
	case is(syncer.ErrUncertain, syncer.ErrStartUncertain, store.ErrBusy, provider.ErrUnavailable, errDatabase):
		return 5
	}
	return 2
}

func run(args []string, stdout, stderr io.Writer) int {
	var err error
	switch {
	case len(args) > 0 && (args[0] == "sync" || args[0] == "export"):
		ctx := context.Background()
		help := syncUsage
		if args[0] == "export" {
			help = exportUsage
			err = exportCommand(ctx, args[1:], stdout)
		} else {
			err = syncCommand(ctx, args[1:], stdout)
		}
		if errors.Is(err, flag.ErrHelp) {
			_, err = fmt.Fprintln(stdout, help)
			break
		}
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) {
				err = fmt.Errorf("database transaction failed (SQLSTATE %s)", pg.Code)
			} else if errors.Is(err, pgx.ErrNoRows) {
				err = errors.New("run not found in this scope")
			}
			_, _ = fmt.Fprintln(stderr, err)
			return exitCode(err)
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
