package alnico_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"testing"
	"time"
)

// Fixture-only shapes for the synthetic refund scenario.
type scope struct {
	Tenant      string `json:"tenant_id"`
	Environment string `json:"environment"`
	Provider    string `json:"provider"`
	Account     string `json:"account_id"`
}

var demo = scope{"tenant_demo", "test", "synthetic", "demo"}

type request struct {
	Scope     scope     `json:"scope"`
	Resource  string    `json:"resource"`
	TimeField string    `json:"time_field"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end_exclusive"`
}

type record struct {
	Scope    scope  `json:"scope"`
	Kind     string `json:"kind"`
	ID       string `json:"record_id"`
	Amount   int64  `json:"amount_minor"`
	Currency string `json:"currency"`
}

type inventoryRow struct {
	record
	Source  string `json:"source"`
	EventID string `json:"provider_event_id"`
}

type refund struct {
	record
	SaleID   string    `json:"sale_id"`
	Occurred time.Time `json:"occurred_at"`
}

type page struct {
	AsOf       time.Time       `json:"as_of"`
	Records    []refund        `json:"records"`
	NextCursor json.RawMessage `json:"next_cursor"`
}

func fixture[T any](t *testing.T, name string) T {
	t.Helper()
	data, err := fs.ReadFile(os.DirFS("testdata/payout-17"), name)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if dec.Decode(new(any)) != io.EOF {
		t.Fatalf("%s: trailing data", name)
	}
	return v
}

func TestPayout17Inventory(t *testing.T) {
	q := fixture[request](t, "request.json")
	if q.Scope != demo || q.Resource != "refund" || q.TimeField != "occurred_at" ||
		!q.Start.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) ||
		!q.End.Equal(time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected refund request: %+v", q)
	}

	inv := fixture[struct {
		Version    string    `json:"schema_version"`
		Scope      scope     `json:"scope"`
		CapturedAt time.Time `json:"captured_at"`
		Coverage   struct {
			Resource string    `json:"resource"`
			Start    time.Time `json:"start"`
			End      time.Time `json:"end_exclusive"`
			Status   string    `json:"status"`
		} `json:"coverage"`
		Rows []inventoryRow `json:"rows"`
	}](t, "inventory.json")
	if inv.Version != "inventory/1" || inv.Scope != q.Scope || inv.Coverage.Status != "incomplete" ||
		inv.Coverage.Resource != q.Resource || !inv.Coverage.Start.Equal(q.Start) || !inv.Coverage.End.Equal(q.End) ||
		!inv.CapturedAt.Equal(time.Date(2026, 3, 3, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected inventory metadata: %+v", inv)
	}

	want := map[string]inventoryRow{
		"ch_017":  {record{demo, "sale", "ch_017", 2450, "USD"}, "webhook", "evt_017"},
		"fee_017": {record{demo, "fee", "fee_017", 75, "USD"}, "fee_file", ""},
	}
	if len(inv.Rows) != len(want) {
		t.Fatalf("expected only the sale and fee, got %+v", inv.Rows)
	}
	for _, row := range inv.Rows {
		if expected, ok := want[row.ID]; !ok || row != expected {
			t.Fatalf("unexpected or duplicate inventory row: %+v", row)
		}
		delete(want, row.ID)
	}
}

func TestPayout17ProviderVisibility(t *testing.T) {
	before := fixture[page](t, "provider/before.json")
	visible := fixture[page](t, "provider/visible.json")
	firstSeen := time.Date(2026, 3, 3, 9, 0, 0, 0, time.UTC)
	if !before.AsOf.Equal(firstSeen.Add(-time.Second)) || before.Records == nil || len(before.Records) != 0 {
		t.Fatalf("expected an empty list just before visibility: %+v", before)
	}
	if !visible.AsOf.Equal(firstSeen) || len(visible.Records) != 1 {
		t.Fatalf("expected one refund at first visibility: %+v", visible)
	}
	if string(before.NextCursor) != "null" || string(visible.NextCursor) != "null" {
		t.Fatal("both snapshots must be terminal pages")
	}
	want := refund{record{demo, "refund", "rf_018", 500, "USD"}, "ch_017", time.Date(2026, 3, 2, 13, 30, 0, 0, time.UTC)}
	if visible.Records[0] != want {
		t.Fatalf("unexpected provider refund: %+v", visible.Records[0])
	}
}

func (q request) includes(r refund) bool {
	return q.Scope == r.Scope && q.Resource == r.Kind &&
		!r.Occurred.Before(q.Start) && r.Occurred.Before(q.End)
}

func TestPayout17RequestBoundaries(t *testing.T) {
	q := fixture[request](t, "request.json")
	visible := fixture[page](t, "provider/visible.json")
	if len(visible.Records) != 1 {
		t.Fatalf("expected one refund, got %d", len(visible.Records))
	}
	r := visible.Records[0]
	for _, tc := range []struct {
		name   string
		change func(*request)
		want   bool
	}{
		{"original", func(*request) {}, true},
		{"different tenant", func(q *request) { q.Scope.Tenant = "tenant_other" }, false},
		{"different account", func(q *request) { q.Scope.Account = "other" }, false},
		{"different environment", func(q *request) { q.Scope.Environment = "other" }, false},
		{"different provider", func(q *request) { q.Scope.Provider = "other" }, false},
		{"at start", func(q *request) { q.Start = r.Occurred }, true},
		{"before start", func(q *request) { q.Start = r.Occurred.Add(time.Second) }, false},
		{"at exclusive end", func(q *request) { q.End = r.Occurred }, false},
		{"before exclusive end", func(q *request) { q.End = r.Occurred.Add(time.Second) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := q
			tc.change(&query)
			if got := query.includes(r); got != tc.want {
				t.Errorf("%s included = %t, want %t", r.ID, got, tc.want)
			}
		})
	}
}

func TestPayout17ExpectedRecovery(t *testing.T) {
	q := fixture[request](t, "request.json")
	visible := fixture[page](t, "provider/visible.json")
	expected := fixture[struct {
		Scope       scope           `json:"scope"`
		Amount      int64           `json:"amount_minor"`
		Currency    string          `json:"currency"`
		RecordID    string          `json:"record_id"`
		Occurred    time.Time       `json:"occurred_at"`
		Observed    time.Time       `json:"observed_at"`
		Observation string          `json:"observation_id"`
		Channel     string          `json:"channel"`
		EventID     json.RawMessage `json:"provider_event_id"`
		UnknownFrom time.Time       `json:"unknown_from"`
		UnknownTo   time.Time       `json:"unknown_end_exclusive"`
		Checkpoint  map[string]int  `json:"checkpoint"`
		Counts      map[string]int  `json:"counts"`
	}](t, "expected.json")
	if len(visible.Records) != 1 || expected.Scope != q.Scope || expected.RecordID != visible.Records[0].ID ||
		expected.Observation != "obs_018" || expected.Channel != "provider_api" || string(expected.EventID) != "null" {
		t.Fatalf("unexpected API observation: %+v", expected)
	}
	r := visible.Records[0]
	if expected.Amount != r.Amount || expected.Currency != r.Currency ||
		!expected.Occurred.Equal(r.Occurred) || !expected.Observed.Equal(visible.AsOf) {
		t.Fatal("recovered money or source timestamps differ from provider evidence")
	}
	if !expected.UnknownFrom.Equal(visible.AsOf) || !expected.UnknownTo.Equal(q.End) ||
		q.End.Sub(visible.AsOf) != 15*time.Hour {
		t.Fatal("terminal page must leave the final 15 hours unknown")
	}
	if !maps.Equal(expected.Checkpoint, map[string]int{"start": 14, "preview": 14, "rollback": 14, "commit": 15}) ||
		!maps.Equal(expected.Counts, map[string]int{"absent": 1, "preview_writes": 0, "imports": 1, "repeat_imports": 0, "deliveries": 0}) {
		t.Fatalf("unexpected recovery checkpoints or counts: %+v", expected)
	}
}

func TestPayout17MigrationInput(t *testing.T) {
	data, err := os.ReadFile("testdata/payout-17/migration/refund.json")
	if err != nil {
		t.Fatal(err)
	}
	// Preserve the exact example/1 source, including its supplemental references.
	const original = "0dcfbdd2b521fc0ef478a536d66ec93bc000da8a43da8c0e26efc63d56932b8b"
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != original {
		t.Fatalf("original migration input changed: SHA-256 %s", got)
	}
}
