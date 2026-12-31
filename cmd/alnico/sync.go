package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
	"github.com/living-metal/alnico/internal/syncer"
)

const usage = `Usage: alnico [help|version|sync|export]
Run alnico sync --help or alnico export --help for options.`

const syncUsage = `Usage:
  alnico sync SOURCE --preview --request FILE --plan-out FILE [--inventory FILE]
  alnico sync SOURCE --apply PLAN --expect-digest DIGEST [--inventory FILE]
  alnico sync SOURCE --resume RUN_ID --plan PLAN [--inventory FILE]

SOURCE is one of:
  --provider-dir DIR [--as-of TIME] [--deny-until TIME]
  --stripe-test (experimental, reads ALNICO_STRIPE_TEST_KEY)

Repeat the same source, clock and inventory options on apply and resume.
--rescan-of RUN_ID is reserved for readers that report an expired cursor.
Set ALNICO_DATABASE_URL and ALNICO_SCOPE. See docs/reference.md for formats and exit codes.`

const exportUsage = `Usage:
  alnico export --run RUN_ID --out DIR [--beryl] [--payout-report CSV]

DIR must not exist. --beryl and --payout-report are experimental.
Set ALNICO_DATABASE_URL and ALNICO_SCOPE. See docs/reference.md for formats and exit codes.`

var errUsage = errors.New("invalid command or flags")
var errPartial = errors.New("partial: inspect coverage and conflicts")
var errDatabase = errors.New("database unavailable or timed out: repeat this command")

const maxInventory = 64 << 20

func input(path string, limit int) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- explicit local operator file
	if err != nil {
		return nil, errors.New("cannot open input file")
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(b) > limit {
		return nil, errors.New("unreadable or oversized input")
	}
	return b, nil
}

func openDB(ctx context.Context, s contract.Scope) (store.DB, error) {
	dsn := os.Getenv("ALNICO_DATABASE_URL")
	if dsn == "" {
		return store.DB{}, errors.New("ALNICO_DATABASE_URL required")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return store.DB{}, connectError(err)
	}
	return store.DB{Conn: conn, Scope: s}, nil
}

// Exhausted resources, shutdown, startup, canceled statements and lock
// timeouts can clear on their own. PostgreSQL has rolled back in each case.
func temporary(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && (strings.HasPrefix(pg.Code, "53") || strings.HasPrefix(pg.Code, "57") || pg.Code == "55P03")
}

// A malformed URL or a rejected role or database needs a fix, so do not
// invite a retry. An unknown host looks the same as an outage.
func connectError(err error) error {
	var config *pgconn.ParseConfigError
	var pg *pgconn.PgError
	if errors.As(err, &config) || (errors.As(err, &pg) && !temporary(err)) {
		return errors.New("database rejected the connection: check ALNICO_DATABASE_URL")
	}
	return errDatabase
}

// A dropped connection surfaces as a driver error that says nothing useful.
// Keep any error that already tells the operator what to do.
func closeDB(ctx context.Context, db store.DB, err error) error {
	if err != nil && exitCode(err) == 2 && (db.Conn.IsClosed() || temporary(err)) {
		err = errDatabase
	}
	_ = db.Conn.Close(ctx)
	return err
}

func scopeFromEnv() (contract.Scope, error) {
	var s contract.Scope
	if contract.Decode([]byte(os.Getenv("ALNICO_SCOPE")), &s) != nil || s.Validate() != nil {
		return s, errors.New("invalid ALNICO_SCOPE")
	}
	return s, nil
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return err
	}
	if err != nil || flags.NArg() != 0 {
		return errUsage
	}
	// An unset shell variable must not silently disable inventory or rescan checks.
	var empty string
	flags.Visit(func(f *flag.Flag) {
		if f.Value.String() == "" {
			empty = f.Name
		}
	})
	if empty != "" {
		return fmt.Errorf("--%s requires a non-empty value", empty)
	}
	return nil
}

func syncCommand(ctx context.Context, args []string, out io.Writer) (err error) {
	flags := flag.NewFlagSet("sync", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	apply := flags.String("apply", "", "")
	resume := flags.String("resume", "", "")
	planPath := flags.String("plan", "", "")
	digest := flags.String("expect-digest", "", "")
	previous := flags.String("rescan-of", "", "")
	preview := flags.Bool("preview", false, "")
	request := flags.String("request", "", "")
	inventoryPath := flags.String("inventory", "", "")
	planOut := flags.String("plan-out", "", "")
	stripe := flags.Bool("stripe-test", false, "")
	dir := flags.String("provider-dir", "", "")
	asOf := flags.String("as-of", "", "")
	deny := flags.String("deny-until", "", "")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *stripe && (*dir != "" || *asOf != "" || *deny != "") {
		return errUsage
	}
	if !*stripe && *dir == "" {
		return errors.New("--provider-dir required: select the synthetic snapshot explicitly")
	}
	scope, err := scopeFromEnv()
	if err != nil {
		return err
	}
	var q contract.Request
	var plan syncer.Plan
	if *preview {
		if *request == "" || *planOut == "" || *apply != "" || *resume != "" || *planPath != "" || *digest != "" {
			return errUsage
		}
		b, err := input(*request, syncer.MaxPlan)
		if err != nil {
			return err
		}
		q, err = contract.ParseRequest(b)
		if err != nil {
			return err
		}
	} else {
		if *previous != "" || *request != "" || *planOut != "" {
			return errUsage
		}
		switch {
		case *apply != "" && *digest != "" && *resume == "" && *planPath == "":
			*planPath = *apply
		case *resume != "" && *planPath != "" && *apply == "" && *digest == "":
		default:
			return errUsage
		}
		b, err := input(*planPath, syncer.MaxPlan)
		if err != nil {
			return err
		}
		if contract.Decode(b, &plan) != nil {
			return errors.New("invalid plan")
		}
		q = plan.Query
	}
	if q.Scope != scope {
		return errors.New("scope mismatch")
	}
	var inv *inventory.File
	if *inventoryPath != "" {
		raw, err := input(*inventoryPath, maxInventory)
		if err != nil {
			return err
		}
		inv, err = inventory.Parse(raw, scope)
		if err != nil {
			return err
		}
	}
	if *stripe != (scope.Provider == "stripe") || q.Validate() != nil {
		return errors.New("request does not match the selected provider or time field")
	}
	var read provider.Reader
	if *stripe {
		read = provider.StripeReader(scope, os.Getenv("ALNICO_STRIPE_TEST_KEY"))
	} else {
		read, err = syntheticReader(*dir, *asOf, *deny)
		if err != nil {
			return err
		}
	}
	db, err := openDB(ctx, scope)
	if err != nil {
		return err
	}
	defer func() { err = closeDB(ctx, db, err) }()
	e := syncer.Engine{DB: db, Inventory: inv, Read: read}
	if !*preview {
		report, err := e.Apply(ctx, plan, *digest, *resume)
		if report.ID != "" {
			if outErr := json.NewEncoder(out).Encode(report); outErr != nil {
				return outErr
			}
		}
		if err != nil {
			return err
		}
		if report.Partial() {
			return errPartial
		}
		return nil
	}
	p, err := e.PreviewRescan(ctx, q, *previous)
	if err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*planOut, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600) // #nosec G304 -- operator-selected new file
	if err != nil {
		return errors.New("cannot create plan: choose an unused path")
	}
	_, err = f.Write(append(data, '\n'))
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.New("cannot write plan")
	}
	if _, err = fmt.Fprintln(out, string(data)); err != nil {
		return err
	}
	if p.Partial() {
		return errPartial
	}
	return nil
}

func exportCommand(ctx context.Context, args []string, out io.Writer) (err error) {
	flags := flag.NewFlagSet("export", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("run", "", "")
	beryl := flags.Bool("beryl", false, "")
	payout := flags.String("payout-report", "", "")
	dir := flags.String("out", "", "")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *id == "" || *dir == "" {
		return errUsage
	}
	scope, err := scopeFromEnv()
	if err != nil {
		return err
	}
	db, err := openDB(ctx, scope)
	if err != nil {
		return err
	}
	defer func() { err = closeDB(ctx, db, err) }()
	e := syncer.Engine{DB: db}
	evidence, err := e.Export(ctx, *id)
	if err != nil {
		return err
	}
	if *payout != "" {
		meta, err := input(*payout+".json", syncer.MaxPlan)
		if err != nil {
			return err
		}
		data, err := input(*payout, maxInventory)
		if err != nil {
			return err
		}
		if err = evidence.AttachPayouts(meta, data); err != nil {
			return err
		}
	}
	evidence.IncludeBeryl = *beryl
	if err = evidence.Write(*dir); err != nil {
		return errors.New("cannot write evidence: use an unused directory")
	}
	if err = json.NewEncoder(out).Encode(evidence.Report); err != nil {
		return err
	}
	if evidence.Report.Partial() {
		return errPartial
	}
	return nil
}

func syntheticReader(dir, asOf, deny string) (provider.Reader, error) {
	src, err := provider.Load(os.DirFS(dir), nil)
	if err != nil {
		return nil, errors.New("cannot load synthetic provider")
	}
	now := src.VisibleAt.Time
	if asOf != "" {
		now, err = time.Parse(time.RFC3339, asOf)
		if err != nil {
			return nil, errors.New("invalid as-of")
		}
	}
	if deny != "" {
		src.DenyUntil.Time, err = time.Parse(time.RFC3339, deny)
		if err != nil {
			return nil, errors.New("invalid deny-until")
		}
	}
	src.Now = func() time.Time { return now }
	return src.Read, nil
}
