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
}

func TestRefundIndex(t *testing.T) {
	f := File{}
	for _, id := range []string{"b", "a", "b", "api", "sale"} {
		row := Row{Record: contract.Record{ID: id, Kind: "refund"}, Source: "webhook"}
		if id == "api" {
			row.Source = "provider_api"
		}
		if id == "sale" {
			row.Kind = "sale"
		}
		f.Rows = append(f.Rows, row)
	}
	idx := f.Refunds()
	hooks := idx.Webhooks(map[string]bool{"a": true, "b": true, "api": true, "sale": true})
	if len(hooks) != 3 || hooks[0].ID != "b" || hooks[1].ID != "a" || hooks[2].ID != "b" {
		t.Fatal(hooks)
	}
	if idx.Status(f.Rows[3].Record) != "present" || idx.Status(contract.Record{ID: "sale", Kind: "refund"}) != "absent" {
		t.Fatal("incorrect inventory match")
	}
}
