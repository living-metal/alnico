package contract

import (
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func FuzzParseRequest(f *testing.F) {
	testdata := os.DirFS("../../testdata")
	for _, name := range []string{"payout-17/request.json", "stripe/request.json"} {
		if b, err := fs.ReadFile(testdata, name); err == nil {
			f.Add(b)
		}
	}
	for _, seed := range []string{
		"",
		"{}",
		`{"scope":{"tenant_id":"t","environment":"test","provider":"synthetic","account_id":"a"},"resource":"refund","time_field":"occurred_at","start":"2026-03-01T00:00:00+01:00","end_exclusive":"2026-03-02T00:00:00+01:00"}`,
		`{"scope":{"tenant_id":"t","environment":"test","provider":"synthetic","account_id":"a"},"resource":"refund","time_field":"occurred_at","start":"2026-03-01T00:00:00.123456789Z","end_exclusive":"2026-03-02T00:00:00Z"}`,
		`{"scope":{"tenant_id":"t","environment":"test","provider":"synthetic","account_id":"a"},"resource":"refund","time_field":"occurred_at","start":"2026-03-01T00:00:00Z","end_exclusive":"2026-03-02T00:00:00Z","extra":1}`,
		`{"scope":{"tenant_id":"t","environment":"test","provider":"stripe","account_id":"acct_1"},"resource":"refund","time_field":"created_at","start":"2026-03-01T00:00:00.5Z","end_exclusive":"2026-03-02T00:00:00Z"}`,
		`{"scope":{"tenant_id":"t","environment":"live","provider":"stripe","account_id":"acct_1"},"resource":"refund","time_field":"created_at","start":"2026-03-01T00:00:00Z","end_exclusive":"2026-03-02T00:00:00Z"}`,
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		q, err := ParseRequest(data)
		if err != nil {
			return
		}
		if err := q.Validate(); err != nil {
			t.Fatalf("accepted invalid request: %v", err)
		}
		if q.Resource != "refund" {
			t.Fatalf("unexpected resource: %q", q.Resource)
		}
		if q.Start.IsZero() || !q.Start.Before(q.End.Time) {
			t.Fatalf("invalid window: [%v, %v)", q.Start, q.End)
		}
		if q.Scope.Provider == "stripe" {
			if q.Scope.Environment != "test" || q.TimeField != "created_at" || q.Start.Unix() < 0 || q.Start.Nanosecond() != 0 || q.End.Nanosecond() != 0 {
				t.Fatalf("accepted invalid stripe request: %+v", q)
			}
		} else if q.TimeField != "occurred_at" {
			t.Fatalf("unexpected time_field: %q", q.TimeField)
		}
		encoded, err := json.Marshal(q)
		if err != nil {
			t.Fatalf("marshal valid request: %v", err)
		}
		again, err := ParseRequest(encoded)
		if err != nil {
			t.Fatalf("re-parse valid request: %v", err)
		}
		if Digest(again) != Digest(q) {
			t.Fatalf("digest mismatch on round-trip")
		}
	})
}

func FuzzDecodeRecordMoney(f *testing.F) {
	scope := Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"}
	for _, seed := range []string{
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_018","amount_minor":500,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"sale","record_id":"ch_017","amount_minor":0,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"fee","record_id":"fee_017","amount_minor":9007199254740991,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_bad","amount_minor":-1,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_bad","amount_minor":1.5,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_bad","amount_minor":9007199254740992,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_bad","amount_minor":18446744073709551616,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_bad","amount_minor":null,"currency":"USD"}`,
		`{"scope":{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"demo"},"kind":"refund","record_id":"rf_bad","amount_minor":500,"currency":"EUR"}`,
	} {
		f.Add([]byte(seed))
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		var r Record
		if err := Decode(data, &r); err != nil {
			return
		}
		if err := r.Validate(scope); err != nil {
			return
		}
		if r.Scope != scope {
			t.Fatalf("scope mismatch: %+v", r.Scope)
		}
		if strings.TrimSpace(r.ID) == "" {
			t.Fatal("accepted empty record_id")
		}
		if r.Kind != "refund" && r.Kind != "sale" && r.Kind != "fee" {
			t.Fatalf("accepted unsupported kind: %q", r.Kind)
		}
		if r.Amount == nil || *r.Amount < 0 || *r.Amount > 9007199254740991 {
			t.Fatalf("accepted out-of-range amount: %v", r.Amount)
		}
		if r.Currency != "USD" {
			t.Fatalf("accepted currency: %q", r.Currency)
		}
	})
}
