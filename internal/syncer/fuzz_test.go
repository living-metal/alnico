package syncer

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
)

func FuzzAttachPayouts(f *testing.F) {
	raw, err := os.ReadFile("../../testdata/stripe/payout.csv")
	if err != nil {
		f.Fatal(err)
	}
	metaBytes, err := os.ReadFile("../../testdata/stripe/payout.csv.json")
	if err != nil {
		f.Fatal(err)
	}
	var baseSrc ReportSource
	if err := contract.Decode(metaBytes, &baseSrc); err != nil {
		f.Fatal(err)
	}
	f.Add(raw, true, "automatic")
	f.Add(raw, false, "automatic")
	f.Add(raw, true, "manual")
	f.Add([]byte("automatic_payout_id,balance_transaction_id,source_id,reporting_category,currency,gross\n\"unterminated"), true, "automatic")
	f.Add([]byte("automatic_payout_id,balance_transaction_id,source_id,reporting_category,currency,gross\npo_demo,txn_a,re_a,refund,usd,-1.75\npo_other,txn_b,re_a,refund_failure,usd,1.75\n"), true, "automatic")
	f.Add([]byte("wrong,header\n1,2\n"), true, "automatic")
	f.Add([]byte(""), true, "automatic")

	amount := int64(175)
	obs := Observation{
		ID: "obs_demo",
		Refund: provider.Refund{
			Record:             contract.Record{Scope: baseSrc.Scope, Kind: "refund", ID: "re_a", Amount: &amount, Currency: "USD"},
			BalanceTransaction: "txn_a",
		},
	}

	f.Fuzz(func(t *testing.T, data []byte, validChecksum bool, payoutType string) {
		src := baseSrc
		src.PayoutType = payoutType
		if validChecksum {
			src.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
		} else {
			src.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
		}
		meta, err := json.Marshal(src)
		if err != nil {
			t.Fatal(err)
		}
		e := Evidence{
			Report:       Report{Query: contract.Request{Scope: baseSrc.Scope}},
			Observations: []Observation{obs},
		}
		err = e.AttachPayouts(meta, data)
		if err != nil {
			if e.Payouts != nil {
				t.Fatal("AttachPayouts set Payouts on error")
			}
			return
		}
		if e.Payouts == nil || len(e.Payouts.Links) != len(e.Observations) {
			t.Fatalf("unexpected payout evidence: %+v", e.Payouts)
		}
		for i, link := range e.Payouts.Links {
			o := e.Observations[i]
			if link.ObservationID != o.ID || link.RefundID != o.Record.ID {
				t.Fatalf("mismatched link identity: %+v", link)
			}
			switch link.Status {
			case "assigned":
				if src.PayoutType != "automatic" || link.Ambiguous || !payoutID.MatchString(link.PayoutID) || link.Transaction != o.BalanceTransaction || link.Row < 2 {
					t.Fatalf("invalid assigned link: %+v (payoutType=%q)", link, src.PayoutType)
				}
			case "unknown":
				if link.PayoutID != "" || link.Transaction != "" || link.Row != 0 {
					t.Fatalf("unknown link carried payout fields: %+v", link)
				}
			default:
				t.Fatalf("unexpected link status: %q", link.Status)
			}
		}
	})
}

func FuzzCheckPlan(f *testing.F) {
	scope := contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "synthetic", Account: "demo"}
	if b, err := os.ReadFile("testdata/plan-1.json"); err == nil {
		var p Plan
		if contract.Decode(b, &p) == nil {
			f.Add(b, p.Digest)
			f.Add(b, "tampered")
		}
	}
	reqBytes, err := os.ReadFile("../../testdata/payout-17/request.json")
	if err == nil {
		if q, err := contract.ParseRequest(reqBytes); err == nil {
			p := Plan{
				ID:         "plan_fuzz",
				Version:    planVersion,
				Connector:  connector(q),
				Query:      q,
				Inventory:  "omitted",
				Checkpoint: 14,
				Pages:      []Summary{{From: q.Start, AsOf: q.End}},
			}
			p.Digest = p.digest()
			if raw, err := json.Marshal(p); err == nil {
				f.Add(raw, p.Digest)
			}
			p.Version = "plan/99"
			p.Digest = p.digest()
			if raw, err := json.Marshal(p); err == nil {
				f.Add(raw, p.Digest)
			}
		}
	}
	f.Add([]byte("{}"), "")
	f.Add([]byte("not json"), "abc")

	engine := Engine{DB: store.DB{Scope: scope}}

	f.Fuzz(func(t *testing.T, data []byte, approved string) {
		var p Plan
		if err := contract.Decode(data, &p); err != nil {
			return
		}
		err := engine.Check(p, approved)
		if err != nil {
			if !errors.Is(err, ErrStale) {
				t.Fatalf("unexpected error from Check: %v", err)
			}
			return
		}
		if p.ID == "" || (p.Version != planVersion && p.Version != planCompact && p.Version != planLegacy) {
			t.Fatalf("accepted invalid plan identity/version: %+v", p)
		}
		if p.Connector != connector(p.Query) || len(p.Pages) == 0 || p.Checkpoint < 0 || p.Query.Scope != scope || p.Query.Validate() != nil || p.Inventory != "omitted" {
			t.Fatalf("accepted invalid plan fields: %+v", p)
		}
		if approved == "" || approved != p.Digest || approved != p.digest() {
			t.Fatalf("accepted unverified digest")
		}
		mutated := p
		mutated.Checkpoint++
		if engine.Check(mutated, approved) == nil {
			t.Fatal("accepted plan with modified checkpoint")
		}
		if engine.Check(p, approved+"0") == nil {
			t.Fatal("accepted plan with modified approval digest")
		}
	})
}
