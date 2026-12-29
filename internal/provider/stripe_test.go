package provider

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
)

type stripeTransport func(*http.Request) (*http.Response, error)

func (f stripeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func stripeScope() contract.Scope {
	return contract.Scope{Tenant: "tenant_demo", Environment: "test", Provider: "stripe", Account: "acct_demo"}
}

const testSecret = "rk_test_fixture"

func reply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestStripeContract(t *testing.T) {
	b, err := os.ReadFile("../../testdata/stripe/manifest.json")
	var m struct {
		Connector string
		Version   string `json:"api_version"`
		Origin    string
		Reads     []string
	}
	if err != nil || json.Unmarshal(b, &m) != nil || m.Connector != StripeProfile || m.Version != stripeVersion || m.Origin != stripeOrigin || strings.Join(m.Reads, ",") != "GET /v1/account,GET /v1/refunds" {
		t.Fatal("manifest drift", err)
	}
	for _, tc := range []struct {
		name, body string
		code       int
		valid      bool
	}{
		{"verified", `{"object":"account","id":"acct_demo","metadata":{}}`, 200, true},
		{"account", `{"object":"account","id":"acct_other"}`, 200, false},
		{"shape", `{"object":"customer","id":"acct_demo"}`, 200, false},
		{"live", `{"object":"account","id":"acct_demo","livemode":true}`, 200, false},
		{"invalid", "private", 200, false},
		{"too large", strings.Repeat(" ", 1<<20) + `{"object":"account","id":"acct_demo"}`, 200, false},
		{"redirect", "private", 302, false},
		{"denied", "private", 403, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			tr := stripeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Method != "GET" || r.URL.String() != stripeOrigin+"/v1/account" || r.Header.Get("Stripe-Version") != stripeVersion || r.Header.Get("Authorization") != "Bearer "+testSecret {
					t.Fatal("unexpected Stripe request")
				}
				res := reply(tc.code, tc.body)
				res.Header.Set("Location", "https://elsewhere.invalid/private")
				return res, nil
			})
			_, err := newStripe(t.Context(), stripeScope(), testSecret, tr)
			if calls != 1 || (err == nil) != tc.valid || err != nil && (strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), testSecret)) {
				t.Fatal(calls, err)
			}
		})
	}
}
func TestStripeRejectsBeforeSending(t *testing.T) {
	tr := stripeTransport(func(*http.Request) (*http.Response, error) { t.Fatal("request escaped"); return nil, nil })
	for _, key := range []string{"", "sk_live_wrong", "pk_test_public", "rk_test_", "rk_test_bad\n"} {
		if _, err := newStripe(t.Context(), stripeScope(), key, tr); err == nil {
			t.Fatal("accepted invalid credential")
		}
	}
	s := stripeScope()
	s.Environment = "live"
	if _, err := newStripe(t.Context(), s, testSecret, tr); err == nil {
		t.Fatal("accepted live")
	}
	for _, target := range []string{"https://api.stripe.com.invalid/v1/refunds", "https://api.stripe.com/v1/charges", "http://api.stripe.com/v1/account", "https://api.stripe.com@evil.invalid/v1/account"} {
		u, _ := url.Parse(target)
		if _, err := stripeGet(t.Context(), tr, testSecret, u); err == nil {
			t.Fatal(target)
		}
	}
}
