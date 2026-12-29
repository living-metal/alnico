package syncer

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
)

// Exit in the child process so rollback depends on PostgreSQL disconnect
// handling rather than a deferred rollback in the application.
func TestCrash(t *testing.T) {
	if point := os.Getenv("ALNICO_CRASH_TEST"); point != "" {
		var p Plan
		if err := json.Unmarshal([]byte(os.Getenv("TEST_PLAN")), &p); err != nil {
			t.Fatal(err)
		}
		ctx := t.Context()
		conn, err := pgx.Connect(ctx, os.Getenv("ALNICO_TEST_DATABASE_URL"))
		if err != nil {
			t.Fatal(err)
		}
		src, err := provider.Load(os.DirFS("../../testdata/payout-17/provider"), func() time.Time { return p.Pages[0].AsOf.Time })
		if err != nil {
			t.Fatal(err)
		}
		src.Records[0].Scope = p.Query.Scope
		e := Engine{DB: store.DB{Conn: conn, Scope: p.Query.Scope}, Read: src.Read}
		_, err = e.apply(ctx, p, p.Digest, "", func(at string) {
			if point == at {
				os.Exit(71)
			}
		})
		t.Fatal("missed crash", err)
	}
	for _, point := range []string{"before", "after"} {
		t.Run(point, func(t *testing.T) {
			e, q, _ := setup(t)
			e.Inventory = nil
			ctx := t.Context()
			p, err := e.Preview(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestCrash$") // #nosec G204 -- re-execute this test binary
			cmd.Env = append(os.Environ(), "ALNICO_CRASH_TEST="+point, "TEST_PLAN="+string(b))
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 71 {
				t.Fatalf("%v %s", err, output)
			}
			want := 0
			if point == "after" {
				want = 1
			}
			if err = e.DB.Within(ctx, true, func(tx pgx.Tx) error {
				var rev, obs, pages int
				err := tx.QueryRow(ctx, "select revision,(select count(*) from alnico.observations),(select count(*) from alnico.pages) from alnico.checkpoints").Scan(&rev, &obs, &pages)
				if err != nil || rev != 14+want || obs != want || pages != want {
					t.Fatal(rev, obs, pages, err)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				report, err := e.Apply(ctx, p, "", p.ID)
				if err != nil || report.Checkpoint != 15 || report.Imports != 1 || !report.Complete {
					t.Fatal(report, err)
				}
			}
		})
	}
}
func TestApprovalAndDrift(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	second := src.Records[0]
	second.ID = "rf_019"
	src.Records = append(src.Records, second)
	src.Limit = 1
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(ctx, p, "wrong", ""); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	if _, err = e.Apply(ctx, p, "", p.ID); err == nil {
		t.Fatal("resume created unapproved run")
	}
	src.Records[1].ID = "rf_changed"
	r, err := e.Apply(ctx, p, p.Digest, "")
	if !errors.Is(err, ErrStale) || r.Checkpoint != 15 || r.Imports != 1 || r.Complete {
		t.Fatal(r, err)
	}
	src.Records[1] = second
	src.Now = func() time.Time { return p.Pages[0].AsOf.Add(-time.Second) }
	if _, err = e.Apply(ctx, p, "", p.ID); err == nil {
		t.Fatal("visibility drift accepted")
	}
	src.Now = func() time.Time { return p.Pages[0].AsOf.Time }
	r, err = e.Apply(ctx, p, p.Digest, "")
	if err != nil || r.Checkpoint != 16 || r.Imports != 2 || !r.Complete {
		t.Fatal(r, err)
	}
}

func TestBatchRollback(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	other := src.Records[0]
	other.ID = "second"
	// JSON can encode a NUL, but PostgreSQL jsonb rejects it in the
	// second payload after the first INSERT has already succeeded.
	other.Status = "invalid\x00status"
	src.Records = append(src.Records, other)
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := e.Apply(ctx, p, p.Digest, ""); err == nil || r.Pages != 0 {
		t.Fatal(r, err)
	}
	out, err := e.Export(ctx, p.ID)
	if err != nil || out.Report.Pages != 0 || len(out.Observations) != 0 {
		t.Fatal(out, err)
	}
	src.Records = src.Records[:1]
	next, err := e.Preview(ctx, q)
	if err != nil || next.Checkpoint != 14 || next.Pages[0].Actions[0].Write != "import" {
		t.Fatal(next, err)
	}
}
