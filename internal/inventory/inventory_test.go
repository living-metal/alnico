package inventory

import (
	"os"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
)

func TestInputs(t *testing.T) {
	b, err := os.ReadFile("../../testdata/payout-17/inventory.json")
	if err != nil {
		t.Fatal(err)
	}
	s := contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"}
	if v, err := Parse(nil, s); v != nil || err != nil {
		t.Fatal("omitted", err)
	}
	empty := string(b[:strings.Index(string(b), "[")]) + "[]}"
	if v, err := Parse([]byte(empty), s); v == nil || err != nil {
		t.Fatal("empty", err)
	}
	for _, n := range []string{"0", "9007199254740991", "2450"} {
		if _, err := Parse([]byte(strings.Replace(string(b), "2450", n, 1)), s); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range [][3]string{{"2450", "-1", "amount_minor"},
		{"2450", "1.5", "amount_minor"},
		{"2450", "9007199254740992", "amount_minor"},
		{"2450", "18446744073709551616", "amount_minor"},
		{"2450", "null", "amount_minor"},
		{"USD", "ZZZ", "currency"},
		{"inventory/1", "inventory/2", "schema_version"},
		{"tenant_demo", "other", "scope"},
		{"fee_file", "webhook", "provider_event_id"}} {
		_, err := Parse([]byte(strings.Replace(string(b), tc[0], tc[1], 1)), s)
		if err == nil || !strings.Contains(err.Error(), tc[2]) {
			t.Errorf("%v: %v", tc, err)
		}
	}
	for _, bad := range []string{"", "{", strings.Replace(string(b), `"account_id": "demo"
      },`, `"account_id": "other"
      },`, 1), string(b) + "{}"} {
		if _, err := Parse([]byte(bad), s); err == nil {
			t.Error("accepted bad inventory")
		}
	}
	collision := strings.ReplaceAll(string(b), `"source":`, `"observation_id":"same", "source":`)
	if _, err := Parse([]byte(collision), s); err == nil || !strings.Contains(err.Error(), "observation_id") {
		t.Fatal(err)
	}
	if _, err := Parse(b, contract.Scope{Tenant: " ", Environment: "test", Provider: "synthetic", Account: "demo"}); err == nil {
		t.Fatal("accepted invalid scope")
	}
	for _, tc := range [][3]string{
		{`"captured_at": "2026-03-03T09:00:00Z",`, "", "captured_at"},
		{`"end_exclusive": "2026-03-04T00:00:00Z"`, `"end_exclusive": "2026-03-01T00:00:00Z"`, "coverage"},
		{`"resource": "refund"`, `"resource": "sale"`, "coverage"},
		{`"status": "incomplete"`, `"status": "unknown"`, "coverage"},
		{`"fee_file"`, `"manual"`, "source"},
	} {
		_, err := Parse([]byte(strings.Replace(string(b), tc[0], tc[1], 1)), s)
		if err == nil || !strings.Contains(err.Error(), tc[2]) {
			t.Errorf("%v: %v", tc, err)
		}
	}
	nullRows := string(b[:strings.Index(string(b), "[")]) + "null}"
	if _, err := Parse([]byte(nullRows), s); err == nil || !strings.Contains(err.Error(), "rows") {
		t.Fatalf("accepted null rows: %v", err)
	}
	// Identical observation_id reuse is accepted when all fields match.
	firstRowStart := strings.Index(string(b), "[") + 1
	firstRowEnd := strings.Index(string(b), "    {")
	secondRowStart := strings.Index(string(b[firstRowEnd+1:]), "    {") + firstRowEnd + 1
	rowObj := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(b[firstRowStart:secondRowStart])), ","))
	rowWithObs := strings.Replace(rowObj, `"source":`, `"observation_id":"obs_same", "source":`, 1)
	dupSame := string(b[:firstRowStart]) + rowWithObs + "," + rowWithObs + "]}"
	if _, err := Parse([]byte(dupSame), s); err != nil {
		t.Fatalf("rejected identical observation_id reuse: %v", err)
	}
}

func TestRefundIndex(t *testing.T) {
	var nilFile *File
	if idx := nilFile.Refunds(); idx != nil {
		t.Fatalf("expected nil index for nil file, got %v", idx)
	}
	var nilIdx *RefundIndex
	if got := nilIdx.Status(contract.Record{ID: "rf_1", Kind: "refund"}); got != "initial" {
		t.Fatalf("expected initial for nil index, got %q", got)
	}
	if hooks := nilIdx.Webhooks(map[string]bool{"rf_1": true}); hooks != nil {
		t.Fatalf("expected nil webhooks for nil index, got %v", hooks)
	}

	scope := contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"}
	otherScope := contract.Scope{Tenant: "other", Environment: "test", Provider: "synthetic", Account: "demo"}
	f := File{Scope: scope}
	for _, id := range []string{"b", "a", "b", "api", "sale"} {
		row := Row{Record: contract.Record{Scope: scope, ID: id, Kind: "refund"}, Source: "webhook"}
		if id == "api" {
			row.Source = "provider_api"
		}
		if id == "sale" {
			row.Kind = "sale"
		}
		f.Rows = append(f.Rows, row)
	}
	f.Rows = append(f.Rows, Row{Record: contract.Record{Scope: otherScope, ID: "foreign", Kind: "refund"}, Source: "webhook"})
	idx := f.Refunds()
	hooks := idx.Webhooks(map[string]bool{"a": true, "b": true, "api": true, "sale": true, "foreign": true})
	if len(hooks) != 3 || hooks[0].ID != "b" || hooks[1].ID != "a" || hooks[2].ID != "b" {
		t.Fatal(hooks)
	}
	if idx.Status(f.Rows[3].Record) != "present" ||
		idx.Status(contract.Record{Scope: scope, ID: "sale", Kind: "refund"}) != "absent" ||
		idx.Status(contract.Record{Scope: otherScope, ID: "api", Kind: "refund"}) != "absent" ||
		idx.Status(contract.Record{Scope: scope, ID: "foreign", Kind: "refund"}) != "absent" {
		t.Fatal("incorrect inventory match")
	}
}
