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
	payouts, readErr := fs.ReadFile(os.DirFS(dir), "payouts.json")
	if err != nil || readErr != nil || json.Unmarshal(b, &m) != nil || m.Files["payouts.json"] != fmt.Sprintf("%x", sha256.Sum256(payouts)) {
		t.Fatal(m, err, readErr)
	}
	metadata := func(src ReportSource, data []byte) []byte {
		src.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
		header, _ := json.Marshal(src)
		return header
	}
	t.Run("transaction identity", func(t *testing.T) {
		// Both transactions are unique and known to this run. Only the
		// exact pairing distinguishes the two equal amounts.
		cents := int64(105)
		a, b := obs, obs
		a.Amount, b.Amount = &cents, &cents
		b.ID, b.Record.ID, b.BalanceTransaction = "obs_b", "re_b", "txn_b"
		header, _, _ := strings.Cut(string(raw), "\n")
		for _, tc := range []struct{ first, second, gross, want string }{
			{"txn_a", "txn_b", "-1.05", "assigned"},
			{"txn_b", "txn_a", "-1.05", "unknown"},
			{"txn_a", "txn_b", "-1.5", "unknown"},
		} {
			data := []byte(fmt.Sprintf("%s\npo_demo,%s,re_a,refund,usd,%s\npo_demo,%s,re_b,refund,usd,%s\n", header, tc.first, tc.gross, tc.second, tc.gross))
			e := base
			e.Observations = []Observation{a, b}
			if err := e.AttachPayouts(metadata(src, data), data); err != nil || e.Payouts == nil || len(e.Payouts.Links) != 2 {
				t.Fatal(tc, err)
			}
			for i, link := range e.Payouts.Links {
				if link.Status != tc.want || link.RefundID != e.Observations[i].Record.ID || (tc.want == "assigned" && link.Transaction != e.Observations[i].BalanceTransaction) || (tc.want == "unknown" && link.PayoutID != "") {
					t.Fatal(tc, link)
				}
			}
		}
	})
	// Keep the checksums valid so only the CSV parser can reject these.
	for _, tc := range []struct{ name, from, to string }{
		{"wrong header", "automatic_payout_id", "payout_id"},
		{"broken row before reversal", "po_demo,txn_sale", "broken,row\npo_demo,txn_return,re_a,adjustment,usd,1.75\npo_demo,txn_sale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(strings.Replace(string(raw), tc.from, tc.to, 1))
			e := base
			if err := e.AttachPayouts(metadata(src, data), data); err == nil || e.Payouts != nil {
				t.Fatal("accepted invalid payout report", err, e.Payouts)
			}
		})
	}
	for _, tc := range []struct{ name, from, to string }{
		{"invalid payout ID", "po_demo", "txn_demo"},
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
			if err := e.AttachPayouts(metadata(src, data), data); err != nil {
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
	// Matching scopes alone cannot authorize another provider or live data.
	for _, profile := range [][2]string{{"synthetic", "test"}, {"stripe", "live"}} {
		other := src
		other.Scope.Provider, other.Scope.Environment = profile[0], profile[1]
		e := base
		e.Report.Query.Scope = other.Scope
		e.Observations = []Observation{obs}
		e.Observations[0].Scope = other.Scope
		if err := e.AttachPayouts(metadata(other, raw), raw); err == nil || e.Payouts != nil {
			t.Fatal("accepted unsupported payout scope", profile)
		}
	}
	for _, invalid := range []func(*Observation){
		func(o *Observation) { o.Scope.Tenant = "another" },
		func(o *Observation) { o.Currency = "EUR" },
		func(o *Observation) { o.Amount = nil },
	} {
		e := base
		e.Observations = []Observation{obs}
		invalid(&e.Observations[0])
		if err := e.AttachPayouts(meta, raw); err == nil || e.Payouts != nil {
			t.Fatal("accepted invalid observation", e.Observations[0])
		}
	}
	for _, bad := range [][2]string{
		{"tenant_demo", "other"}, {"test", "other"}, {"stripe", "other"}, {"acct_demo", "other"},
		{"itemized.7", "itemized.6"}, {src.SHA256, strings.Repeat("0", 64)}, {"frr_demo", ""}, {"automatic", ""},
	} {
		invalid := strings.Replace(string(meta), bad[0], bad[1], 1)
		for _, e := range []Evidence{base, {Report: base.Report}} {
			if err := e.AttachPayouts([]byte(invalid), raw); err == nil || e.Payouts != nil {
				t.Fatal(bad, len(e.Observations))
			}
		}
	}
}
