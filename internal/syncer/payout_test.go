package syncer

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
)

func TestScopedPayoutReport(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/stripe/payout.csv")
	if err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile("../../testdata/stripe/payout.csv.json")
	var src ReportSource
	if err != nil || contract.Decode(meta, &src) != nil {
		t.Fatal(err)
	}
	amount := int64(175)
	obs := Observation{ID: "obs_demo", Refund: provider.Refund{Record: contract.Record{Scope: src.Scope, Kind: "refund", ID: "re_a", Amount: &amount, Currency: "USD"}, BalanceTransaction: "txn_a"}}
	base := Evidence{Report: Report{Query: contract.Request{Scope: src.Scope}}, Observations: []Observation{obs}}
	if base.Payouts != nil || len(base.Observations) != 1 {
		t.Fatal("missing report")
	}
	valid := base
	if err = valid.AttachPayouts(meta, raw); err != nil {
		t.Fatal(err)
	}
	link := valid.Payouts.Links[0]
	if link.Status != "assigned" || link.PayoutID != "po_demo" || link.ObservationID != obs.ID || link.Row != 2 || valid.Payouts.Source != src {
		t.Fatal(valid)
	}
	dir := t.TempDir() + "/out"
	if err = valid.Write(dir); err != nil {
		t.Fatal(err)
	}
	b, err := fs.ReadFile(os.DirFS(dir), "manifest.json")
	var m Manifest
	if err != nil || json.Unmarshal(b, &m) != nil || m.Files["payouts.json"] == "" {
		t.Fatal(m, err)
	}
	for _, tc := range []struct{ name, from, to string }{
		{"other category", ",refund,", ",adjustment,"},
		{"missing transaction", "txn_a", ""},
		{"same amount", "txn_a,re_a", "txn_b,re_b"}, {"transaction only", "re_a", ""}, {"other refund", "re_a", "re_b"},
		{"reversal after", "po_demo,txn_sale", "po_other,txn_return,re_a,refund_failure,usd,1.75\npo_demo,txn_sale"},
		{"reversal before", "po_demo,txn_a", "po_other,txn_return,re_a,adjustment,usd,1.75\npo_demo,txn_a"},
		{"ambiguous", "po_demo,txn_sale", "po_other,txn_b,re_a,refund,usd,-1.75\npo_demo,txn_sale"},
		{"duplicate transaction", "txn_sale", "txn_a"}, {"manual", "", ""}, {"no payout", "po_demo", ""}, {"currency", "usd", "eur"}, {"amount", "-1.75", "-1.74"}, {"wrong transaction", "txn_a", "txn_b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := src
			want := obs
			if tc.name == "missing transaction" {
				want.BalanceTransaction = ""
			}
			e := base
			e.Observations = []Observation{want}
			data := []byte(strings.Replace(string(raw), tc.from, tc.to, 1))
			if tc.name == "manual" {
				src.PayoutType = "manual"
			}
			src.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
			header, _ := json.Marshal(src)
			if err := e.AttachPayouts(header, data); err != nil {
				t.Fatal(err)
			}
			if e.Payouts.Links[0].Ambiguous != (tc.name == "ambiguous" || strings.HasPrefix(tc.name, "reversal")) {
				t.Fatal(e.Payouts.Links)
			}
			if e.Payouts.Links[0].Status != "unknown" || e.Payouts.Links[0].PayoutID != "" || !reflect.DeepEqual(e.Observations, []Observation{want}) {
				t.Fatal(e)
			}
		})
	}
	for _, key := range []string{"tenant_demo", "test", "stripe", "acct_demo", "itemized.7", src.SHA256} {
		e := base
		if err := e.AttachPayouts([]byte(strings.Replace(string(meta), key, "other", 1)), raw); err == nil || e.Payouts != nil {
			t.Fatal(key)
		}
	}
}
