package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
)

// addWebhooks appends one refund webhook per provider record.
func addWebhooks(e Engine, records []provider.Refund) []inventory.Row {
	var rows []inventory.Row
	for i, r := range records {
		rows = append(rows, inventory.Row{Record: r.Record, Source: "webhook",
			EventID: fmt.Sprintf("evt_%024d", i), ObservationID: fmt.Sprintf("receipt_%020d", i)})
	}
	e.Inventory.Rows = append(e.Inventory.Rows, rows...)
	return rows
}

func numbered(r provider.Refund, n int) []provider.Refund {
	records := make([]provider.Refund, n)
	for i := range records {
		records[i] = r
		records[i].ID = fmt.Sprintf("rf_%024d", i)
	}
	return records
}

// asLegacy rebuilds the plan/1 encoding from the inventory rows.
func asLegacy(p Plan, inv *inventory.File, cursors []string) Plan {
	p.Version = "plan/1"
	p.Pages = append([]Summary{}, p.Pages...)
	for i := range p.Pages {
		seen := map[string]bool{}
		for _, d := range p.Pages[i].Actions {
			seen[d.ID] = true
		}
		p.Pages[i].Receipts = nil
		p.Pages[i].Webhooks = inv.Refunds().Webhooks(seen)
		p.Pages[i].Digest = p.Pages[i].digest(cursors[i])
	}
	p.Digest = p.digest()
	return p
}

func TestMatchingInventoryFitsPlan(t *testing.T) {
	const refunds = 10_000
	e, q, src := setup(t)
	ctx := t.Context()
	src.Records = numbered(src.Records[0], refunds)
	for i := range src.Records {
		sale := e.Inventory.Rows[0]
		sale.ID = fmt.Sprintf("ch_%024d", i)
		sale.EventID = fmt.Sprintf("evt_sale_%024d", i)
		e.Inventory.Rows = append(e.Inventory.Rows, sale)
	}
	webhooks := addWebhooks(e, src.Records)
	p, out := scan(ctx, t, e, q)
	b, err := json.Marshal(p)
	if err != nil || len(b)+1 > MaxPlan || len(p.Pages) != 100 {
		t.Fatal(len(b), len(p.Pages), err)
	}
	if out.Report.Imports != refunds || len(out.Observations) != refunds || out.Report.Inventory["present"] != refunds || len(p.Unconfirmed) != 0 {
		t.Fatal(out.Report.Imports, len(out.Observations), out.Report.Inventory)
	}
	if !reflect.DeepEqual(out.Report.Webhooks, webhooks) {
		t.Fatal("webhook evidence changed")
	}
	// The same evidence did not fit in the earlier format.
	b, err = json.Marshal(asLegacy(p, e.Inventory, make([]string, len(p.Pages))))
	if err != nil || len(b) <= MaxPlan {
		t.Fatal("workload no longer exercises the limit", len(b), err)
	}
}

func TestOversizedUnconfirmedInventory(t *testing.T) {
	e, q, src := setup(t)
	addWebhooks(e, numbered(src.Records[0], 200_000))
	_, err := e.Preview(t.Context(), q)
	if err == nil || !strings.Contains(err.Error(), "200000 inventory refunds") || !strings.Contains(err.Error(), "Limit the inventory") {
		t.Fatal(err)
	}
}

// The fixture was written by the build that introduced plan/1 webhooks.
func TestLegacyPlanDigest(t *testing.T) {
	b, err := os.ReadFile("testdata/plan-1.json")
	if err != nil {
		t.Fatal(err)
	}
	var p Plan
	if err = contract.Decode(b, &p); err != nil {
		t.Fatal(err)
	}
	const digest = "007b905d8a0d86b8f4b3061efb1dec0ea132be822e07f89152377b963c0f5af9"
	if p.Digest != digest || p.digest() != digest || p.Pages[0].digest("") != p.Pages[0].Digest {
		t.Fatal("legacy digest changed")
	}
	hooks := p.report(1).Webhooks
	if len(hooks) != 2 || hooks[0].EventID != "evt_018" || hooks[0].ObservationID != "receipt_018" || hooks[1].EventID != "evt_018b" || hooks[0].Scope != p.Query.Scope {
		t.Fatal(hooks)
	}
}

// Each file was saved by a build that wrote its version. A renamed or dropped
// field would change the digest and strand every approved plan.
func TestSavedPlanDigests(t *testing.T) {
	for file, want := range map[string]string{
		"plan-2.json": "newer",
		"plan-3.json": "stale",
	} {
		b, err := fs.ReadFile(os.DirFS("testdata"), file)
		if err != nil {
			t.Fatal(err)
		}
		var p Plan
		if err = contract.Decode(b, &p); err != nil {
			t.Fatal(file, err)
		}
		if p.Digest != p.digest() || p.Pages[0].digest("") != p.Pages[0].Digest || p.Pages[0].Actions[0].Relation != want {
			t.Fatal(file, "saved plan no longer matches its approval")
		}
	}
}

func TestLegacyWebhookResume(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	src.Limit = 1
	src.Records = numbered(src.Records[0], 2)
	webhooks := addWebhooks(e, src.Records)
	current, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	p := asLegacy(current, e.Inventory, []string{"page-1", ""})
	e.Read = func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
		if cursor != "" {
			return provider.Page{}, context.Canceled
		}
		return src.Read(ctx, q, cursor)
	}
	if r, err := e.Apply(ctx, p, p.Digest, ""); !errors.Is(err, context.Canceled) || r.Pages != 1 {
		t.Fatal(r, err)
	}
	paused, err := e.Export(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(paused.Report.Webhooks, webhooks[:1]) {
		t.Fatal(paused, err)
	}
	e.Read = src.Read
	r, err := e.Apply(ctx, p, "", p.ID)
	if err != nil || !r.Complete || r.Imports != 2 {
		t.Fatal(r, err)
	}
	out, err := e.Export(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(out.Report, r) || !reflect.DeepEqual(r.Webhooks, webhooks) {
		t.Fatal(out, err)
	}
	// Only the plan digest may differ between the two formats.
	want := current.report(2)
	want.Digest = r.Digest
	if !reflect.DeepEqual(r, want) {
		t.Fatal(r, want)
	}
}

func TestExportRequiresEveryRevision(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	src.Records = numbered(src.Records[0], 2)
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.start(ctx, p, false, nil); err != nil {
		t.Fatal(err)
	}
	if out, err := e.Export(ctx, p.ID); err != nil || out.Observations == nil || len(out.Observations) != 0 {
		t.Fatal(out, err)
	}
	// Record a valid page result without its observations.
	if err = e.DB.Within(ctx, false, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "insert into alnico.pages(run_id,ordinal,cursor,result) values($1,1,'',$2)", p.ID, p.Pages[0])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if out, err := e.Export(ctx, p.ID); err == nil {
		t.Fatal("exported missing evidence", out)
	}
}
