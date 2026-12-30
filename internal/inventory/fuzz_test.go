package inventory

import (
	"os"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
)

func FuzzParseInventory(f *testing.F) {
	scope := contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"}
	if b, err := os.ReadFile("../../testdata/payout-17/inventory.json"); err == nil {
		f.Add(b)
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"schema_version":"inventory/1","scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"captured_at":"2026-03-03T09:00:00Z","coverage":{"resource":"refund","start":"2026-03-01T00:00:00Z","end_exclusive":"2026-03-04T00:00:00Z","status":"complete"},"rows":[]}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		if data == nil {
			return
		}
		inv, err := Parse(data, scope)
		if err != nil {
			return
		}
		if inv == nil {
			t.Fatal("expected non-nil inventory for non-nil data")
		}
		if inv.Version != "inventory/1" || inv.Scope != scope || inv.Captured.IsZero() || inv.Rows == nil {
			t.Fatalf("accepted invalid inventory header: %+v", inv)
		}
		if inv.Coverage.Validate() != nil || inv.Coverage.Resource != "refund" || (inv.Coverage.Status != "complete" && inv.Coverage.Status != "incomplete") {
			t.Fatalf("accepted invalid inventory coverage: %+v", inv.Coverage)
		}
		idx := inv.Refunds()
		ids := map[string]bool{}
		for i, row := range inv.Rows {
			if err := row.Validate(scope); err != nil {
				t.Fatalf("accepted invalid row %d: %v", i, err)
			}
			if row.Source == "webhook" && strings.TrimSpace(row.EventID) == "" {
				t.Fatalf("accepted webhook row %d without provider_event_id", i)
			}
			if row.Kind == "refund" {
				if idx.Status(row.Record) != "present" {
					t.Fatalf("expected refund row %d to be present", i)
				}
				ids[row.ID] = true
			}
		}
		for _, hook := range idx.Webhooks(ids) {
			if hook.Kind != "refund" || hook.Source != "webhook" || hook.Scope != scope {
				t.Fatalf("unexpected webhook row: %+v", hook)
			}
		}
	})
}
