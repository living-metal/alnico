package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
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

// NewStripe checks the key owner's identity. Never route requests using an
// account ID from the plan, or accept a caller-supplied credential origin.
func NewStripe(ctx context.Context, scope contract.Scope, key string) (*Stripe, error) {
	return newStripe(ctx, scope, key, nil)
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
	return getPage(req, &client, 12*time.Second, false)
}
