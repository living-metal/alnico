package syncer

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
)

func scan(ctx context.Context, t *testing.T, e Engine, q contract.Request) (Plan, Evidence) {
	t.Helper()

	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Apply(ctx, p, p.Digest, "")
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.Export(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(out.Report, r) {
		t.Fatal(out, r, err)
	}
	return p, out
}

func newClient(t *testing.T, e Engine) Engine {
	t.Helper()
	conn, err := pgx.ConnectConfig(t.Context(), e.DB.Conn.Config())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(t.Context()) })
	e.DB.Conn = conn
	return e
}

func TestLateWebhookAndReorderedOverlap(t *testing.T) {
	e, q, src := setup(t)
	src.Limit = 1
	original := src.Records[0]
	other := original
	other.ID = "rf_other"
	src.Records = []provider.Refund{original, other, original}
	first, out := scan(t.Context(), t, e, q)
	if out.Report.Inventory["absent"] != 2 || out.Report.Imports != 2 || out.Report.Repeats != 1 || len(out.Observations) != 2 {
		t.Fatal(out)
	}
	src.Now = func() time.Time { return q.End.Time }
	late := original
	late.ID = "rf_late"
	src.Records = []provider.Refund{other, original, late, original}
	e.Inventory.Rows = append(e.Inventory.Rows, inventory.Row{Record: original.Record, Source: "webhook", EventID: "late-event", ObservationID: "receipt-1"})
	_, again := scan(t.Context(), t, e, q)
	if again.Report.Imports != 1 || again.Report.Repeats != 3 || len(again.Observations) != 3 || again.Report.Inventory["present"] != 1 || again.Report.Inventory["absent"] != 2 || len(again.Report.Webhooks) != 1 || again.Report.Webhooks[0].EventID != "late-event" {
		t.Fatal(again)
	}
	if !reflect.DeepEqual(out.Observations[0], again.Observations[0]) || again.Observations[0].EventID != nil || again.Observations[0].Record.ID != "rf_018" {
		t.Fatal(again)
	}
	old, err := e.Export(t.Context(), first.ID)
	if err != nil || !reflect.DeepEqual(old, out) {
		t.Fatal(old, err)
	}
}

func TestRevisionOrderAndConflictHistory(t *testing.T) {
	for _, ordered := range []bool{true, false} {
		e, q, src := setup(t)
		src.Now = func() time.Time { return q.End.Time }
		if ordered {
			src.Records[0].ProviderRevision = 2
		}
		src.Records[0].Status = "pending"
		original := src.Records[0]
		first, out := scan(t.Context(), t, e, q)
		wantRelation := "unordered"
		count := 2
		if ordered {
			for _, tc := range []struct {
				revision int64
				relation string
			}{{3, "newer"}, {1, "stale"}} {
				src.Records[0].ProviderRevision = tc.revision
				p, revision := scan(t.Context(), t, e, q)
				if p.Pages[0].Actions[0].Relation != tc.relation || revision.Report.Partial() || revision.Report.Imports != 1 {
					t.Fatal(p, revision)
				}
			}
			src.Records[0] = original
			count = 4
			wantRelation = "reused_revision"
		}
		src.Records[0].Status = "succeeded"
		p, conflict := scan(t.Context(), t, e, q)
		if p.Pages[0].Actions[0].Relation != wantRelation || len(conflict.Report.Conflicts) != 1 || len(conflict.Observations) != count || !conflict.Report.Partial() {
			t.Fatal(p, conflict)
		}
		if len(conflict.portableRefunds()) != 0 {
			t.Fatal("conflicted refund exported as a debit")
		}
		for _, o := range conflict.Observations {
			if !o.Conflict || o.RevisionState != "" {
				t.Fatal("invalid conflict metadata", o)
			}
		}
		e = newClient(t, e)
		for _, r := range []provider.Refund{src.Records[0], original} {
			src.Records[0] = r
			_, repeat := scan(t.Context(), t, e, q)
			if repeat.Report.Repeats != 1 || repeat.Report.Imports != 0 || !reflect.DeepEqual(repeat.Report.Conflicts, conflict.Report.Conflicts) || !reflect.DeepEqual(repeat.Observations, conflict.Observations) {
				t.Fatal(repeat)
			}
		}
		old, err := e.Export(t.Context(), first.ID)
		if err != nil || !reflect.DeepEqual(old, out) {
			t.Fatal(old, err)
		}
	}
}

func TestOffsetIndependentRevisions(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		e, q, src := setup(t)
		ctx := t.Context()
		src.Now = func() time.Time { return q.End.Time }
		original := src.Records[0]
		original.Occurred.Time = original.Occurred.In(time.FixedZone("east", 3600))
		src.Records[0] = original
		var stored string
		if legacy {
			stored = contract.Digest(original)
			obs := Observation{Version: "observation/1", Refund: original, ID: "legacy", Channel: "provider_api", Observed: q.End, Revision: stored, Action: "import"}
			if err := e.DB.Within(ctx, false, func(tx pgx.Tx) error {
				// Older scans could persist both the original offset and a
				// false conflict for the same instant written in UTC.
				duplicate := obs
				duplicate.ID, duplicate.Action = "utc", "conflict"
				duplicate.Occurred.Time = duplicate.Occurred.UTC()
				duplicate.Revision = contract.Digest(duplicate.Refund)
				_, err := tx.Exec(ctx, `insert into alnico.observations(id,record_id,revision,action,payload)
					values ($1,$2,$3,'import',$4),($5,$2,$6,'conflict',$7)`,
					obs.ID, original.ID, stored, obs, duplicate.ID, duplicate.Revision, duplicate)
				return err
			}); err != nil {
				t.Fatal(err)
			}
		} else {
			_, first := scan(ctx, t, e, q)
			stored = first.Observations[0].Revision
			if stored == contract.Digest(original) {
				t.Fatal("raw offset used as revision")
			}
		}
		for _, zone := range []*time.Location{time.UTC, time.FixedZone("west", -7*3600)} {
			src.Records[0].Occurred.Time = original.Occurred.In(zone)
			plan, out := scan(ctx, t, e, q)
			if plan.Partial() || out.Report.Partial() || out.Report.Imports != 0 || out.Report.Repeats != 1 || len(out.Observations) != 1 || out.Observations[0].Revision != stored || out.Observations[0].Occurred.Format(time.RFC3339) != original.Occurred.Format(time.RFC3339) {
				t.Fatal(out)
			}
		}
		src.Records[0].Occurred.Time = original.Occurred.Add(time.Second)
		p, out := scan(ctx, t, e, q)
		if !p.Partial() || !out.Report.Partial() || len(out.Observations) != 2 {
			t.Fatal(out)
		}
	}
}

func TestOrderedRefundDebits(t *testing.T) {
	for _, scenario := range []string{"late", "superseded", "same page", "next page", "both succeeded"} {
		t.Run(scenario, func(t *testing.T) {
			e, q, src := setup(t)
			ctx := t.Context()
			src.Now = func() time.Time { return q.End.Time }
			older, newer := src.Records[0], src.Records[0]
			older.ProviderRevision, older.Status = 1, "succeeded"
			newer.ProviderRevision, newer.Status = 2, "failed"
			switch scenario {
			case "late":
				src.Records = []provider.Refund{newer}
				scan(ctx, t, e, q)
				src.Records = []provider.Refund{older}
			case "superseded":
				src.Records = []provider.Refund{older}
				initial, first := scan(ctx, t, e, q)
				src.Records = []provider.Refund{newer}
				scan(ctx, t, e, q)
				historical, err := e.Export(ctx, initial.ID)
				if err != nil || len(first.portableRefunds()) != 1 || !reflect.DeepEqual(first, historical) {
					t.Fatal("later run rewrote earlier evidence", err)
				}
				src.Records = []provider.Refund{older}
			default:
				if scenario == "next page" {
					src.Limit = 1
				}
				if scenario == "both succeeded" {
					newer.Status = "succeeded"
				}
				src.Records = []provider.Refund{older, newer}
			}
			for range 2 {
				_, out := scan(ctx, t, e, q)
				if out.Report.Partial() || len(out.Observations) != len(src.Records) {
					t.Fatal(out)
				}
				for _, o := range out.Observations {
					if (o.RevisionState == "stale") != (o.ProviderRevision == 1) {
						t.Fatal("unexpected revision state", o)
					}
				}
				rows := out.portableRefunds()
				if newer.Status == "succeeded" {
					if len(rows) != 1 || rows[0].Extensions["alnico"].Revision != newer.RevisionKey() {
						t.Fatal(rows)
					}
				} else if len(rows) != 0 {
					t.Fatal("outdated refund exported as a debit", rows)
				}
			}
		})
	}
}

func TestLegacyRepeats(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	plain := src.Records[0]
	plain.ID = "rf_plain"
	src.Records = append(src.Records, plain)
	src.Records[0].ProviderRevision = 2
	src.Records[0].Status = "failed"
	scan(ctx, t, e, q)
	src.Records[0].ProviderRevision = 1
	src.Records[0].Status = "succeeded"
	scan(ctx, t, e, q)
	for _, version := range []string{"plan/1", "plan/2"} {
		p, err := e.Preview(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		d := &p.Pages[0].Actions[0]
		if d.Write != "repeat" || d.Relation != "stale" || p.Pages[0].Actions[1].Write != "repeat" {
			t.Fatal(d)
		}
		// Old plans didn't record whether an ordered repeat was stale.
		p.Version = version
		d.Relation = ""
		p.Pages[0].Digest = p.Pages[0].digest("")
		p.Digest = p.digest()
		if _, err = e.Apply(ctx, p, p.Digest, ""); err != nil {
			t.Fatal(err)
		}
		if _, err = e.Apply(ctx, p, "", p.ID); err != nil {
			t.Fatal(err)
		}
		out, err := e.Export(ctx, p.ID)
		if err != nil || len(out.Observations) != 2 || out.Observations[0].RevisionState != "unverified" || out.Observations[1].RevisionState != "" {
			t.Fatal(err, out)
		}
		if rows := out.portableRefunds(); len(rows) != 1 || rows[0].Source.RecordID != plain.ID || rows[0].Direction != "debit" || rows[0].Amount == nil || *rows[0].Amount != 500 {
			t.Fatal(version, rows)
		}
	}
}

func TestLegacyNewerImport(t *testing.T) {
	for _, version := range []string{"plan/1", "plan/2"} {
		e, q, src := setup(t)
		ctx := t.Context()
		src.Records[0].ProviderRevision, src.Records[0].Status = 1, "pending"
		scan(ctx, t, e, q)
		src.Records[0].ProviderRevision, src.Records[0].Status = 2, "succeeded"
		p, err := e.Preview(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if d := p.Pages[0].Actions[0]; d.Write != "import" || d.Relation != "newer" {
			t.Fatal(d)
		}
		// Both legacy formats bound the newer relation on imports.
		p.Version = version
		p.Digest = p.digest()
		if _, err = e.Apply(ctx, p, p.Digest, ""); err != nil {
			t.Fatal(version, err)
		}
		out, err := e.Export(ctx, p.ID)
		if err != nil || out.Report.Imports != 1 || len(out.Observations) != 1 || out.Observations[0].RevisionState != "" {
			t.Fatal(version, out, err)
		}
		if rows := out.portableRefunds(); len(rows) != 1 || rows[0].Direction != "debit" || rows[0].Extensions["alnico"].Revision != src.Records[0].RevisionKey() {
			t.Fatal(version, rows)
		}
	}
}
