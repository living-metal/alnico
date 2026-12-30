package provider

import (
	"context"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
)

func FuzzStripeRead(f *testing.F) {
	testdata := os.DirFS("../../testdata/stripe")
	reqBytes, err := fs.ReadFile(testdata, "request.json")
	if err != nil {
		f.Fatal(err)
	}
	q, err := contract.ParseRequest(reqBytes)
	if err != nil {
		f.Fatal(err)
	}
	for _, name := range []string{"first.json", "last.json"} {
		if b, err := fs.ReadFile(testdata, name); err == nil {
			f.Add(b, "")
			f.Add(b, "pyr_z:1772409600")
		}
	}
	for _, seed := range []struct {
		body   string
		cursor string
	}{
		{`{"object":"list","url":"/v1/refunds","has_more":false,"data":[]}`, ""},
		{`{"object":"list","url":"/v1/refunds","has_more":true,"data":[]}`, ""},
		{`{"object":"list","url":"/v1/refunds","has_more":false,"livemode":true,"data":[]}`, ""},
		{`{"object":"list","url":"/v1/refunds","has_more":false,"account":"acct_other","data":[]}`, ""},
		{`{"object":"list","url":"/v1/refunds","has_more":false,"data":[{"object":"refund","id":"re_1","charge":"ch_1","created":1772409600,"currency":"usd","amount":-5,"status":"succeeded"}]}`, ""},
		{`{"object":"list","url":"/v1/refunds","has_more":false,"data":[{"object":"refund","id":"re_1","charge":"ch_1","created":1772409600,"currency":"usd","amount":100,"status":"succeeded","livemode":true}]}`, ""},
		{`not json`, "bad-cursor"},
	} {
		f.Add([]byte(seed.body), seed.cursor)
	}

	f.Fuzz(func(t *testing.T, body []byte, cursor string) {
		s := Stripe{
			scope: q.Scope,
			key:   testSecret,
			asOf:  q.End,
			transport: stripeTransport(func(*http.Request) (*http.Response, error) {
				return reply(http.StatusOK, string(body)), nil
			}),
		}
		page, err := s.Read(context.Background(), q, cursor)
		if err != nil {
			if strings.Contains(err.Error(), testSecret) {
				t.Fatalf("error leaked Stripe key: %v", err)
			}
			return
		}
		if err := page.Validate(q); err != nil {
			t.Fatalf("accepted invalid Stripe page: %v", err)
		}
		if !page.VisibilityPending {
			t.Fatal("Stripe page must keep VisibilityPending true")
		}
		if len(page.Records) > 100 {
			t.Fatalf("accepted >100 records: %d", len(page.Records))
		}
		prev := q.End.Unix() - 1
		for i, r := range page.Records {
			if r.Scope != q.Scope || r.Currency != "USD" || r.Amount == nil || *r.Amount < 0 || *r.Amount > 9007199254740991 {
				t.Fatalf("record %d violated scope/money invariant: %+v", i, r)
			}
			if !refundID.MatchString(r.ID) || !chargeID.MatchString(r.SaleID) {
				t.Fatalf("record %d violated ID invariant: %+v", i, r)
			}
			if r.BalanceTransaction != "" && !balanceID.MatchString(r.BalanceTransaction) {
				t.Fatalf("record %d violated balance_transaction invariant: %q", i, r.BalanceTransaction)
			}
			if r.Occurred.Unix() > prev || !q.Contains(r.Occurred) {
				t.Fatalf("record %d violated ordering/window invariant: %v > %d", i, r.Occurred, prev)
			}
			prev = r.Occurred.Unix()
		}
		if page.Next != "" && len(page.Records) == 0 {
			t.Fatal("non-empty cursor with empty page")
		}
	})
}
