package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
	"github.com/living-metal/alnico/internal/syncer"
)

func TestRun(t *testing.T) {
	t.Setenv("ALNICO_DATABASE_URL", "")
	const usage = "Usage: alnico [help|version|sync|export]\nRun alnico sync --help or alnico export --help for options.\n"
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"no args", nil, 0, usage, ""},
		{"help", []string{"help"}, 0, usage, ""},
		{"version", []string{"--version"}, 0, "alnico dev (unknown)\n", ""},
		{"unknown command", []string{"invalid", "--cursor=private"}, 2, "", usage},
		{"unexpected argument", []string{"version", "private"}, 2, "", usage},
		{"sync help", []string{"sync", "--help"}, 0, syncUsage + "\n", ""},
		{"export help", []string{"export", "-h"}, 0, exportUsage + "\n", ""},
		{"misspelled flag", []string{"sync", "--previw"}, 2, "", "invalid command or flags\n"},
		{"empty payout report", []string{"export", "--run", "run-id", "--out", "unused", "--payout-report", ""}, 2, "", "--payout-report requires a non-empty value\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tc.args, &out, &errOut)
			if code != tc.code || out.String() != tc.stdout || errOut.String() != tc.stderr {
				t.Fatalf("got exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
			}
		})
	}
}

func TestPreviewRejectsMixedScopeBeforeConnecting(t *testing.T) {
	t.Setenv("ALNICO_SCOPE", `{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"other"}`)
	var out, diag bytes.Buffer
	code := run([]string{"sync", "--provider-dir", "../../testdata/payout-17/provider", "--preview", "--request", "../../testdata/payout-17/request.json", "--plan-out", "unused"}, &out, &diag)
	if code == 0 || !bytes.Contains(diag.Bytes(), []byte("scope mismatch")) || out.Len() != 0 {
		t.Fatal(code, out.String(), diag.String())
	}
}

func TestRequireProvider(t *testing.T) {
	for _, mode := range []string{"--preview", "--apply=plan.json", "--resume=run-id"} {
		var out, diag bytes.Buffer
		if code := run([]string{"sync", mode}, &out, &diag); code != 2 || !strings.Contains(diag.String(), "--provider-dir required") || out.Len() != 0 {
			t.Fatal(code, diag.String())
		}
	}
}

func TestLargeInventoryInput(t *testing.T) {
	t.Setenv("ALNICO_SCOPE", `{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"}`)
	t.Setenv("ALNICO_DATABASE_URL", "")
	const fixture = "../../testdata/payout-17/"
	data, err := os.ReadFile(fixture + "inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	path := dir + "/inventory.json"
	if err = root.WriteFile("inventory.json", append(data, bytes.Repeat([]byte(" "), 4<<20)...), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--preview", "--provider-dir", fixture + "provider", "--request", fixture + "request.json", "--plan-out", "unused", "--inventory", path}
	if err = syncCommand(t.Context(), args, &bytes.Buffer{}); err == nil || err.Error() != "ALNICO_DATABASE_URL required" {
		t.Fatal("large inventory rejected before connecting", err)
	}
	args[4] = path
	if err = syncCommand(t.Context(), args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "oversized") {
		t.Fatal(err)
	}
}

func TestPreviewRejectsExplicitlyEmptyFlags(t *testing.T) {
	t.Setenv("ALNICO_SCOPE", `{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"}`)
	t.Setenv("ALNICO_DATABASE_URL", "")
	const fixture = "../../testdata/payout-17/"
	args := []string{"sync", "--preview", "--provider-dir", fixture + "provider", "--request", fixture + "request.json", "--plan-out", "unused"}
	for _, name := range []string{"inventory", "rescan-of", "as-of", "deny-until"} {
		for _, form := range [][]string{{"--" + name, ""}, {"--" + name + "="}} {
			var out, diag bytes.Buffer
			code := run(append(args, form...), &out, &diag)
			if code != 2 || out.Len() != 0 || !strings.Contains(diag.String(), "--"+name) {
				t.Errorf("%q got exit %d and %q", form, code, diag.String())
			}
		}
	}
	// Omitting these flags is valid and reaches the database connection.
	var out, diag bytes.Buffer
	if run(args, &out, &diag) != 2 || !strings.Contains(diag.String(), "ALNICO_DATABASE_URL required") {
		t.Fatal(diag.String())
	}
}

// These values are part of the v1 contract in docs/reference.md.
func TestExitCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{
		{errUsage, 2},
		{errors.New("scope mismatch"), 2},
		{provider.ErrSnapshot, 2}, // Fix the directory. The approval still holds.
		{errPartial, 3},
		{syncer.ErrStale, 4},
		{provider.ErrCursor, 4},
		{syncer.ErrUncertain, 5},
		{syncer.ErrStartUncertain, 5},
		{store.ErrBusy, 5},
		{errDatabase, 5},
		{fmt.Errorf("HTTP 503: %w", provider.ErrUnavailable), 5},
		{connectError(&pgconn.PgError{Code: "53300"}), 5}, // Too many connections.
		{connectError(&pgconn.PgError{Code: "57P03"}), 5}, // Starting up.
		{connectError(&pgconn.PgError{Code: "28P01"}), 2}, // Wrong password.
		{connectError(&pgconn.PgError{Code: "3D000"}), 2}, // Unknown database.
	} {
		if got := exitCode(tc.err); got != tc.code {
			t.Errorf("%v: got exit %d, want %d", tc.err, got, tc.code)
		}
	}
	for code, want := range map[string]bool{"57014": true, "55P03": true, "53200": true, "42P01": false, "23505": false} {
		if got := temporary(fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code})); got != want {
			t.Errorf("%s: temporary = %v", code, got)
		}
	}
}

// Only a failure that can clear on its own may invite a retry.
func TestDatabaseConnectionExit(t *testing.T) {
	t.Setenv("ALNICO_SCOPE", `{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"}`)
	for _, tc := range []struct {
		name, dsn, stderr string
		code              int
	}{
		{"unreachable", "postgres://alnico_app:private@127.0.0.1:1/alnico?sslmode=disable", "database unavailable", 5},
		{"malformed", "postgres://alnico_app:private@127.0.0.1:bad/alnico", "check ALNICO_DATABASE_URL", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ALNICO_DATABASE_URL", tc.dsn)
			var out, diag bytes.Buffer
			code := run([]string{"export", "--run", "run-id", "--out", "unused"}, &out, &diag)
			if code != tc.code || out.Len() != 0 || !strings.Contains(diag.String(), tc.stderr) || strings.Contains(diag.String(), "private") {
				t.Fatal(code, out.String(), diag.String())
			}
		})
	}
}
