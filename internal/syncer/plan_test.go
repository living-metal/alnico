package syncer

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
)

func setup(t *testing.T) (Engine, contract.Request, *provider.Synthetic) {
	t.Helper()
	dsn := os.Getenv("ALNICO_TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("ALNICO_REQUIRE_DB") == "1" {
			t.Fatal("test database required")
		}
		t.Skip("set ALNICO_TEST_DATABASE_URL")
	}
	conn, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	dir := os.DirFS("../../testdata/payout-17/provider")
	src, err := provider.Load(dir, func() time.Time { return time.Date(2026, 3, 3, 9, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("../../testdata/payout-17/request.json")
	if err != nil {
		t.Fatal(err)
	}
	q, err := contract.ParseRequest(data)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("../../testdata/payout-17/inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := inventory.Parse(data, q.Scope)
	if err != nil {
		t.Fatal(err)
	}
	q.Scope.Tenant = rand.Text()
	inv.Scope = q.Scope
	for i := range inv.Rows {
		inv.Rows[i].Scope = q.Scope
	}
	src.Records[0].Scope = q.Scope
	db := store.DB{Conn: conn, Scope: q.Scope}
	if err = db.Within(t.Context(), false, func(tx pgx.Tx) error {
		_, e := tx.Exec(t.Context(), "insert into alnico.checkpoints(query_key,revision) values($1,14)", queryKey(q))
		return e
	}); err != nil {
		t.Fatal(err)
	}
	return Engine{DB: db, Read: src.Read, Inventory: inv}, q, src
}

func TestReadOnlyPreview(t *testing.T) {
	e, q, s := setup(t)
	ctx := t.Context()
	if _, err := e.DB.Conn.Exec(ctx, "set default_transaction_read_only=on"); err != nil {
		t.Fatal(err)
	}
	s.Records = append(s.Records, s.Records[0])
	s.Limit = 1
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if p.Checkpoint != 14 || len(p.Pages) != 2 || p.Pages[0].Actions[0].Write != "import" || p.Pages[1].Actions[0].Write != "repeat" {
		t.Fatal(p)
	}
	raw, err := json.Marshal(p)
	if err != nil || bytes.Contains(raw, []byte("page-1")) {
		t.Fatal("cursor leaked", err)
	}
	if err = e.Check(p, p.Digest); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Plan){
		func(c *Plan) { c.Checkpoint++ }, func(c *Plan) { c.Query.Scope.Account = "other" }, func(c *Plan) { c.Query.End = c.Query.Start }, func(c *Plan) { c.Pages[1].Digest = "changed" },
	} {
		var c Plan
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		change(&c)
		if e.Check(c, p.Digest) == nil {
			t.Fatal("accepted drift")
		}
	}
	e.Inventory.Rows = nil
	if e.Check(p, p.Digest) == nil {
		t.Fatal("accepted changed inventory")
	}
	s.Records[0].Amount = nil
	if _, err = e.Preview(ctx, q); err == nil {
		t.Fatal("accepted malformed page")
	}
	if err = e.DB.Within(ctx, true, func(tx pgx.Tx) error {
		var n int
		err := tx.QueryRow(ctx, "select (select count(*) from alnico.runs)+(select count(*) from alnico.pages)+(select count(*) from alnico.observations)+(select sum(revision) from alnico.checkpoints)").Scan(&n)
		if n != 14 {
			t.Fatal(n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVisibilityAndInventoryCoverage(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	q.End.Time = q.End.Add(-24 * time.Hour)
	e.Inventory.Coverage.Start.Time = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	e.Inventory.Coverage.End.Time = time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)
	now := src.VisibleAt.Add(-time.Second)
	src.Now = func() time.Time { return now }
	p, out := scan(ctx, t, e, q)
	if !p.Partial() || !out.Report.Partial() || out.Report.Imports != 0 || len(p.Coverage) != 1 || p.Coverage[0].Status != "unknown" || out.Report.Coverage[0].Status != "unknown" {
		t.Fatal(p, out)
	}
	now = src.VisibleAt.Time
	visible, after := scan(ctx, t, e, q)
	if visible.Partial() || after.Report.Partial() || after.Report.Imports != 1 || after.Report.Inventory["absent"] != 1 {
		t.Fatal(visible, after)
	}
	if visible.InventoryCoverage == nil || after.Report.InventoryCoverage == nil || *visible.InventoryCoverage != e.Inventory.Coverage || *after.Report.InventoryCoverage != e.Inventory.Coverage {
		t.Fatal(visible, after)
	}
	old, err := e.Export(ctx, p.ID)
	if err != nil || old.Report.Coverage[0].Status != "unknown" {
		t.Fatal(old, err)
	}
}
