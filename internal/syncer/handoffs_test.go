package syncer

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
)

func payoutFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("../../testdata/payout-17"), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// example/1 had no direction. Only migrate the pinned API refund variant.
// Compare the decoded JSON independently to catch missing fields, including null.
func TestBerylRefundMigration(t *testing.T) {
	raw := payoutFile(t, "migration/refund.json")
	var old portable
	if err := contract.Decode(raw, &old); err != nil || old.Version != "example/1" || old.Kind != "refund" || old.Source.Channel != "provider_api" || old.Source.EventID != nil || old.Direction != "" {
		t.Fatal(err, old)
	}
	old.Version, old.Direction = BerylCandidate, "debit"
	b, err := json.Marshal(old)
	var round portable
	if err != nil || contract.Decode(b, &round) != nil || !reflect.DeepEqual(old, round) {
		t.Fatal(err, string(b))
	}
	var want, got map[string]json.RawMessage
	if json.Unmarshal(raw, &want) != nil || json.Unmarshal(b, &got) != nil {
		t.Fatal("invalid fixture")
	}
	want["schema_version"] = json.RawMessage(`"beryl.observation/0.1"`)
	want["direction"] = json.RawMessage(`"debit"`)
	expected, _ := json.Marshal(want)
	actual, _ := json.Marshal(got)
	if !bytes.Equal(expected, actual) {
		t.Fatal(string(actual), string(expected))
	}
}

// This fixture binding is the only place where Bronze sandbox names are
// mapped onto the synthetic Payout 17 scope. It is never a runtime alias.
func bronzeInventory(t *testing.T, hand *inventory.File) *inventory.File {
	t.Helper()
	var b struct {
		Version                                string `json:"schema_version"`
		ID                                     string `json:"observation_id"`
		Tenant                                 string `json:"tenant_id"`
		Environment, Kind, Direction, Currency string
		Source                                 source
		Amount                                 *int64 `json:"amount_minor"`
	}
	if err := json.Unmarshal(payoutFile(t, "handoffs/bronze.json"), &b); err != nil {
		t.Fatal(err)
	}
	demo := contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"}
	if hand.Scope != demo || b.Tenant != "00000000-0000-7000-8000-000000000001" || b.Environment != "sandbox" || b.Source.Provider != "stripe" || b.Source.Account != "acct_demo" || b.Version != BerylCandidate || b.Source.Channel != "webhook" || b.Source.EventID == nil || b.ID == "" || b.Direction != "credit" || b.Kind != "sale" {
		t.Fatal("unmapped Bronze fixture")
	}
	sale := inventory.Row{Record: contract.Record{Scope: demo, Kind: b.Kind, ID: b.Source.RecordID, Amount: b.Amount, Currency: b.Currency}, Source: b.Source.Channel, EventID: *b.Source.EventID, ObservationID: b.ID}
	var fee inventory.Row
	if err := contract.Decode(payoutFile(t, "handoffs/fee.json"), &fee); err != nil || fee.Source != "fee_file" {
		t.Fatal(err)
	}
	file := *hand
	file.Rows = []inventory.Row{sale, fee}
	payload, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	derived, err := inventory.Parse(payload, demo)
	if err != nil {
		t.Fatal(err)
	}
	sale.ObservationID = "" // The hand-authored file predates the Bronze receipt ID.
	if !reflect.DeepEqual(hand.Rows, []inventory.Row{sale, fee}) {
		t.Fatal("inventories disagree")
	}
	return derived
}

func TestPayout17Handoffs(t *testing.T) {
	e, q, _ := setup(t)
	ctx := t.Context()
	hand, err := inventory.Parse(payoutFile(t, "inventory.json"), contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	derived := bronzeInventory(t, hand)
	first, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// Bind both fixture inventories to the same isolated test tenant.
	derived.Scope = q.Scope
	for i := range derived.Rows {
		derived.Rows[i].Scope = q.Scope
	}
	e.Inventory = derived
	second, out := scan(ctx, t, e, q)
	if first.Inventory == second.Inventory || !reflect.DeepEqual(first.Pages, second.Pages) || out.Report.Imports != 1 || out.Report.Inventory["absent"] != 1 || !out.Report.Partial() {
		t.Fatal("unexpected recovery")
	}
	out.IncludeBeryl = true
	dir := t.TempDir() + "/evidence"
	if err = out.Write(dir); err != nil {
		t.Fatal(err)
	}
	files := os.DirFS(dir)
	raw, err := fs.ReadFile(files, "beryl.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := fs.ReadFile(files, "manifest.json")
	var manifest Manifest
	if err != nil || json.Unmarshal(m, &manifest) != nil || manifest.Files["beryl.json"] != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		t.Fatal("unbound export")
	}
	var rows []portable
	if contract.Decode(raw, &rows) != nil || len(rows) != 1 || !reflect.DeepEqual(rows, out.portableRefunds()) {
		t.Fatal(string(raw))
	}
	r := rows[0]
	if r.ID != out.Observations[0].ID || r.Source.EventID != nil || r.Source.Channel != "provider_api" || r.Tenant != q.Scope.Tenant || r.Source.Account != q.Scope.Account || r.Source.Provider != q.Scope.Provider || r.Environment != q.Scope.Environment || r.Direction != "debit" || !reflect.DeepEqual(r.References, []reference{{"provider.sale", "ch_017"}}) {
		t.Fatal(r)
	}
	checkSettlement(t, r, q.Scope)
}

func table(t *testing.T, name string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(bytes.NewReader(payoutFile(t, "handoffs/"+name+".csv"))).ReadAll()
	if err != nil || len(rows) < 2 {
		t.Fatal(err)
	}
	return rows[1:]
}

// Hematite fixture consumer. Only the independently complete provider file
// contributes amounts. An API observation can annotate an existing row.
func checkSettlement(t *testing.T, r portable, scope contract.Scope) {
	t.Helper()
	cents := func(v string) int64 {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			t.Fatal(v)
		}
		return n
	}
	provider := table(t, "provider")
	ledger := table(t, "ledger")
	bank := table(t, "bank")
	if len(bank) != 1 || len(provider) != 3 || len(ledger) != 3 {
		t.Fatal("incomplete files")
	}
	type entry struct {
		kind          string
		amount        int64
		observationID string
	}
	entries := map[string]entry{}
	var providerTotal, ledgerTotal int64
	for _, p := range provider {
		if p[0] != "tenant_demo" || p[1] != scope.Environment || p[2] != scope.Provider || p[3] != scope.Account || p[4] != "payout_17" || p[8] != "USD" {
			t.Fatal(p)
		}
		amount := cents(p[7])
		switch p[6] {
		case "fee", "refund":
			amount = -amount
		case "sale":
		default:
			t.Fatal(p)
		}
		if _, exists := entries[p[5]]; exists {
			t.Fatal("duplicate provider row", p)
		}
		entries[p[5]] = entry{kind: p[6], amount: amount}
		providerTotal += amount
	}
	for _, l := range ledger {
		if l[0] != "tenant_demo" || l[1] != scope.Environment || l[2] != "clearing_demo" || l[3] != "payout_17" || l[8] != "USD" {
			t.Fatal(l)
		}
		amount := cents(l[7])
		switch l[6] {
		case "out":
			amount = -amount
		case "in":
		default:
			t.Fatal(l)
		}
		if a, ok := entries[l[5]]; !ok || a.amount != amount {
			t.Fatal(l)
		}
		ledgerTotal += amount
	}
	b := bank[0]
	if b[0] != "tenant_demo" || b[1] != scope.Environment || b[2] != "bank_demo" || b[3] != "dep_022" || b[4] != "settle_17" || b[6] != "USD" {
		t.Fatal(b)
	}
	deposit := cents(b[5])
	refund, ok := entries[r.Source.RecordID]
	if !ok || r.Kind != refund.kind || r.Kind != "refund" || r.ID == "" || r.Currency != "USD" || r.Amount == nil || refund.amount != -*r.Amount {
		t.Fatal("unmatched API evidence")
	}
	refund.observationID = r.ID
	entries[r.Source.RecordID] = refund
	if entries["rf_018"].observationID != r.ID || len(entries) != 3 {
		t.Fatal("refund duplicated or detached")
	}
	var after int64
	for _, row := range entries {
		after += row.amount
	}
	if after != providerTotal || providerTotal != 1875 || ledgerTotal != 1875 || deposit != 1870 || after-deposit != 5 {
		t.Fatal(providerTotal, ledgerTotal, deposit, after)
	}
}

func TestBerylRefundStatus(t *testing.T) {
	for _, status := range []string{"pending", "failed", "requires_action", "canceled", "", "succeeded"} {
		var o Observation
		o.Scope.Provider = "stripe"
		o.Status = status
		rows := (Evidence{Observations: []Observation{o}}).portableRefunds()
		if (len(rows) == 1) != (status == "succeeded") {
			t.Fatal(status, rows)
		}
	}
}

func TestBerylUnorderedFailure(t *testing.T) {
	e, q, src := setup(t)
	src.Records[0].Status = "succeeded"
	_, first := scan(t.Context(), t, e, q)
	src.Records[0].Status = "failed"
	_, changed := scan(t.Context(), t, e, q)
	if len(first.portableRefunds()) != 1 || len(changed.Observations) != 2 || len(changed.portableRefunds()) != 0 {
		t.Fatal(first, changed)
	}
}
