package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/living-metal/alnico/internal/contract"
)

const stripeVersion = "2025-03-31.basil"
const stripeOrigin = "https://api.stripe.com"
const StripeProfile = "stripe-refunds/1@" + stripeVersion

var stripeKey = regexp.MustCompile(`^(sk|rk)_test_[A-Za-z0-9]+$`)
var stripeAccount = regexp.MustCompile(`^acct_[A-Za-z0-9]+$`)

type Stripe struct {
	scope     contract.Scope
	key       string
	transport http.RoundTripper
	asOf      contract.Instant
}

// StripeReader verifies the key owner on the first page read. A finished
// run can return its stored report without credentials or network access.
func StripeReader(scope contract.Scope, key string) Reader {
	var src *Stripe
	return func(ctx context.Context, q contract.Request, cursor string) (Page, error) {
		if src == nil {
			var err error
			src, err = newStripe(ctx, scope, key, nil)
			if err != nil {
				return Page{}, err
			}
		}
		return src.Read(ctx, q, cursor)
	}
}

func newStripe(ctx context.Context, scope contract.Scope, key string, tr http.RoundTripper) (*Stripe, error) {
	if scope.Validate() != nil || scope.Provider != "stripe" || scope.Environment != "test" || !stripeAccount.MatchString(scope.Account) || !stripeKey.MatchString(key) {
		return nil, errors.New("expected a Stripe test account and test secret or restricted key")
	}
	u, _ := url.Parse(stripeOrigin + "/v1/account")
	b, err := stripeGet(ctx, tr, key, u)
	if err != nil {
		return nil, err
	}
	var account struct {
		Object, ID string
		Live       bool `json:"livemode"`
	}
	if json.Unmarshal(b, &account) != nil || account.Object != "account" || account.ID != scope.Account || account.Live {
		return nil, errors.New("unexpected Stripe account or mode")
	}
	return &Stripe{scope: scope, key: key, transport: tr, asOf: contract.Instant{Time: time.Now().UTC()}}, nil
}

func stripeGet(ctx context.Context, tr http.RoundTripper, key string, u *url.URL) ([]byte, error) {
	if u.Scheme != "https" || u.Host != "api.stripe.com" || u.User != nil || u.Opaque != "" || u.RawPath != "" || (u.Path != "/v1/account" && u.Path != "/v1/refunds") {
		return nil, errors.New("unsupported Stripe endpoint")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid Stripe request")
	}
	req.Header.Set("Stripe-Version", stripeVersion)
	req.Header.Set("Authorization", "Bearer "+key)
	client := http.Client{Timeout: 5 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return getPage(req, &client, 12*time.Second)
}

var refundID = regexp.MustCompile(`^(re|pyr)_[A-Za-z0-9]+$`)
var chargeID = regexp.MustCompile(`^(ch|py)_[A-Za-z0-9]+$`)
var balanceID = regexp.MustCompile(`^txn_[A-Za-z0-9]+$`)

// Decode the pinned fields only. Stripe can also return metadata and other
// attributes which must not enter observations, diagnostics or fingerprints.
type stripeMode struct {
	Account *string `json:"account"`
	Live    bool    `json:"livemode"`
}

func (m stripeMode) matches(s contract.Scope) bool {
	return !m.Live && (m.Account == nil || *m.Account == s.Account)
}

type stripeList struct {
	stripeMode
	Object, URL string
	More        *bool `json:"has_more"`
	Data        []json.RawMessage
}

// Return fixed reasons only. Neither Stripe values nor raw decoding
// errors belong in operator diagnostics.
func decodeRefund(raw json.RawMessage, q contract.Request, latest int64, seen map[string]bool) (Refund, error) {
	var item struct {
		stripeMode
		Object, ID, Charge, Currency, Status string
		Amount, Created                      *int64
		Balance                              *string `json:"balance_transaction"`
	}
	switch {
	case json.Unmarshal(raw, &item) != nil || item.Object != "refund":
		return Refund{}, errors.New("invalid refund shape")
	case !item.matches(q.Scope):
		return Refund{}, errors.New("unexpected account or mode")
	case !refundID.MatchString(item.ID):
		return Refund{}, errors.New("invalid refund ID")
	case seen[item.ID]:
		return Refund{}, errors.New("repeated refund ID")
	case !chargeID.MatchString(item.Charge):
		return Refund{}, errors.New("missing or unsupported charge")
	case item.Currency != "usd":
		return Refund{}, errors.New("unsupported currency")
	case item.Created == nil || *item.Created > latest || *item.Created < q.Start.Unix():
		return Refund{}, errors.New("creation time outside window or out of order")
	}
	switch item.Status {
	case "pending", "requires_action", "succeeded", "failed", "canceled":
	default:
		return Refund{}, errors.New("missing or unsupported status")
	}
	r := Refund{Record: contract.Record{Scope: q.Scope, Kind: q.Resource, ID: item.ID, Amount: item.Amount, Currency: "USD"}, SaleID: item.Charge, Status: item.Status, Occurred: contract.Instant{Time: time.Unix(*item.Created, 0).UTC()}}
	if item.Balance != nil {
		if !balanceID.MatchString(*item.Balance) {
			return Refund{}, errors.New("invalid balance transaction ID")
		}
		r.BalanceTransaction = *item.Balance
	}
	return r, nil
}

// Read keeps the last creation second alongside Stripe's cursor so order
// checks also work across a restart. Equal timestamps retain Stripe's order.
func (s *Stripe) Read(ctx context.Context, q contract.Request, cursor string) (Page, error) {
	if q.Validate() != nil || q.Scope != s.scope || q.End.After(s.asOf.Time) {
		return Page{}, errors.New("expected a closed Stripe creation window in the configured scope")
	}
	params := url.Values{"limit": {"100"}, "created[gte]": {strconv.FormatInt(q.Start.Unix(), 10)}, "created[lt]": {strconv.FormatInt(q.End.Unix(), 10)}}
	latest := q.End.Unix() - 1
	seen := map[string]bool{}
	if cursor != "" {
		id, sec, ok := strings.Cut(cursor, ":")
		n, err := strconv.ParseInt(sec, 10, 64)
		if !ok || !refundID.MatchString(id) || err != nil || n < q.Start.Unix() || n > latest {
			return Page{}, ErrCursor
		}
		latest = n
		params.Set("starting_after", id)
		seen[id] = true
	}
	u, _ := url.Parse(stripeOrigin + "/v1/refunds")
	u.RawQuery = params.Encode()
	b, err := stripeGet(ctx, s.transport, s.key, u)
	if errors.Is(err, errResponseTooLarge) {
		return Page{}, fmt.Errorf("%w: narrow the window and preview again", err)
	}
	if err != nil {
		return Page{}, err
	}
	var list stripeList
	if json.Unmarshal(b, &list) != nil || list.Object != "list" || list.URL != "/v1/refunds" || !list.matches(q.Scope) || list.More == nil || list.Data == nil || len(list.Data) > 100 || (*list.More && len(list.Data) == 0) {
		return Page{}, errPage
	}
	// A list of current objects supplies no completeness watermark.
	p := Page{Received: contract.Instant{Time: time.Now().UTC()}, From: q.Start, AsOf: s.asOf, VisibilityPending: true, Records: []Refund{}}
	for i, raw := range list.Data {
		r, err := decodeRefund(raw, q, latest, seen)
		if err != nil {
			return Page{}, fmt.Errorf("records[%d]: %w", i, err)
		}
		seen[r.ID] = true
		latest = r.Occurred.Unix()
		p.Records = append(p.Records, r)
	}
	if *list.More {
		p.Next = p.Records[len(p.Records)-1].ID + ":" + strconv.FormatInt(latest, 10)
	}
	if err := p.Validate(q); err != nil {
		return Page{}, err
	}
	return p, nil
}
