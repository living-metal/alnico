package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
		{"unauthorized", "private", 401, false},
		{"forbidden", "private", 403, false},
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
			if (tc.code == 401 || tc.code == 403) && !strings.Contains(err.Error(), "check credentials and read permissions") {
				t.Fatal(err)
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
	for _, bad := range []string{"live", "provider", "account"} {
		s := stripeScope()
		switch bad {
		case "live":
			s.Environment = "live"
		case "provider":
			s.Provider = "synthetic"
		case "account":
			s.Account = "demo"
		}
		if _, err := newStripe(t.Context(), s, testSecret, tr); err == nil {
			t.Fatal("accepted invalid scope", s)
		}
	}
	for _, target := range []string{"https://api.stripe.com.invalid/v1/refunds", "https://api.stripe.com/v1/charges", "http://api.stripe.com/v1/account", "https://api.stripe.com@evil.invalid/v1/account", "https://user@api.stripe.com/v1/account", "https://api.stripe.com/%761/account"} {
		u, _ := url.Parse(target)
		if _, err := stripeGet(t.Context(), tr, testSecret, u); err == nil {
			t.Fatal(target)
		}
	}
}

func stripeFile(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("../../testdata/stripe"), name+".json")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestStripePages(t *testing.T) {
	q, err := contract.ParseRequest([]byte(stripeFile(t, "request")))
	if err != nil {
		t.Fatal(err)
	}
	first, last := stripeFile(t, "first"), stripeFile(t, "last")
	calls := 0
	tr := stripeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/account" {
			return reply(200, `{"id":"acct_demo","object":"account"}`), nil
		}
		if r.Method != "GET" || r.URL.Host != "api.stripe.com" || r.URL.Path != "/v1/refunds" || r.Header.Get("Stripe-Version") != stripeVersion || r.Header.Get("Authorization") != "Bearer "+testSecret {
			t.Fatal("unexpected request")
		}
		want := url.Values{"created[gte]": {"1772323200"}, "created[lt]": {"1772582400"}, "limit": {"100"}}
		body := first
		if calls == 1 {
			want.Set("starting_after", "pyr_z")
			body = last
		}
		calls++
		if r.URL.RawQuery != want.Encode() {
			t.Fatal(r.URL.RawQuery)
		}
		return reply(200, body), nil
	})
	s, err := newStripe(t.Context(), q.Scope, testSecret, tr)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.Read(t.Context(), q, "")
	if err != nil || a.Next == "" || !a.VisibilityPending || len(a.Records) != 2 || a.Records[1].SaleID != "py_sale" {
		t.Fatal(a, err)
	}
	b, err := s.Read(t.Context(), q, a.Next)
	if err != nil || b.Next != "" || len(b.Records) != 2 || calls != 2 {
		t.Fatal(b, err)
	}
	r := b.Records[0]
	if r.ID != "re_a" || r.SaleID != "ch_sale" || r.Scope != q.Scope || r.Status != "succeeded" || r.Currency != "USD" || *r.Amount != 175 || r.BalanceTransaction != "txn_a" || !r.Occurred.Equal(a.Records[1].Occurred.Time) || !b.Records[1].Occurred.Equal(q.Start.Time) {
		t.Fatal(r)
	}
}
func TestStripePageSizeAndStatuses(t *testing.T) {
	q, err := contract.ParseRequest([]byte(stripeFile(t, "request")))
	if err != nil {
		t.Fatal(err)
	}
	statuses := []string{"pending", "requires_action", "succeeded", "failed", "canceled"}
	var rows []string
	for i := range 101 {
		rows = append(rows, fmt.Sprintf(`{"object":"refund","id":"re_%d","charge":"ch_demo","created":1772409600,"currency":"usd","amount":105,"status":"%s"}`, i, statuses[i%len(statuses)]))
	}
	for _, n := range []int{100, 101} {
		body := `{"object":"list","url":"/v1/refunds","has_more":false,"data":[` + strings.Join(rows[:n], ",") + `]}`
		s := Stripe{scope: q.Scope, asOf: q.End, transport: stripeTransport(func(*http.Request) (*http.Response, error) { return reply(200, body), nil })}
		page, err := s.Read(t.Context(), q, "")
		if n > 100 {
			if !errors.Is(err, errPage) {
				t.Fatal("accepted oversized list", err)
			}
			continue
		}
		if err != nil || len(page.Records) != n {
			t.Fatal(n, err)
		}
		for i, row := range page.Records {
			if row.Status != statuses[i%len(statuses)] {
				t.Fatal(i, row.Status)
			}
		}
	}
}

func TestStripeTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		tr := stripeTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) != min(5*time.Second, 12*time.Second-time.Since(start)) {
				t.Fatal("unexpected attempt deadline", deadline)
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		_, err := newStripe(t.Context(), stripeScope(), testSecret, tr)
		if err == nil || calls != 3 || time.Since(start) != 12*time.Second {
			t.Fatal(calls, time.Since(start), err)
		}
	})
}

func TestStripeInvalidPage(t *testing.T) {
	q, err := contract.ParseRequest([]byte(stripeFile(t, "request")))
	if err != nil {
		t.Fatal(err)
	}
	first := stripeFile(t, "first")
	for _, bad := range [][2]string{
		{"1772582399", "1772582400"}, {"1772582399", "1772323199"}, {"1772582399", "1772323200"},
		{`"has_more"`, `"wrong"`}, {`"list"`, `"charge"`}, {"pyr_z", "re_new"}, {"usd", "eur"}, {"225", "-1"},
		{`"re_new"`, `"re_new","livemode":true`}, {`"re_new"`, `"re_new","account":"acct_other"`},
		{`"list"`, `"list","account":"acct_other"`}, {`"list"`, `"list","livemode":true`},
		{"/v1/refunds", "/v1/charges"}, {"re_new", "ch_new"}, {`"refund"`, `"charge"`},
		{"pending", "unexpected"}, {"ch_sale", ""}, {"txn_z", "invalid"},
	} {
		body := strings.Replace(first, bad[0], bad[1], 1)
		s := Stripe{scope: q.Scope, asOf: q.End, transport: stripeTransport(func(*http.Request) (*http.Response, error) { return reply(200, body), nil })}
		if _, err := s.Read(t.Context(), q, ""); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestStripeReadBoundaries(t *testing.T) {
	q, err := contract.ParseRequest([]byte(stripeFile(t, "request")))
	if err != nil {
		t.Fatal(err)
	}
	last := stripeFile(t, "last")
	const cursor = "pyr_z:1772409600"
	for _, tc := range []struct{ name, body, want string }{
		{"newer than cursor", strings.Replace(last, "1772409600", "1772409601", 1), "records[0]: creation time"},
		{"repeated cursor", strings.Replace(last, "re_a", "pyr_z", 1), "records[0]: repeated refund ID"},
		{"missing creation time", strings.Replace(last, "1772409600", "null", 1), "records[0]: creation time"},
		{"null amount", strings.Replace(last, "175", "null", 1), "records[0].amount_minor"},
		{"oversize", strings.Repeat(" ", 1<<20) + last, "narrow the window"},
		{"null rows", `{"object":"list","url":"/v1/refunds","has_more":false,"data":null}`, "invalid provider page"},
		{"missing rows", `{"object":"list","url":"/v1/refunds","has_more":true,"data":[]}`, "invalid provider page"},
		{"currency", strings.Replace(last, "usd", "private", 1), "records[0]: unsupported currency"},
		{"charge", strings.Replace(last, "ch_old", "private", 1), "records[1]: missing or unsupported charge"},
		{"status", strings.Replace(last, `"pending"`, "null", 1), "records[1]: missing or unsupported status"},
		{"shape", strings.Replace(last, `"ch_old"`, `{"id":"private"}`, 1), "records[1]: invalid refund shape"},
		{"amount", strings.Replace(last, "175", "-1", 1), "records[0].amount_minor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Stripe{scope: q.Scope, asOf: q.End, transport: stripeTransport(func(*http.Request) (*http.Response, error) { return reply(200, tc.body), nil })}
			if _, err := s.Read(t.Context(), q, cursor); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
		})
	}
	s := Stripe{scope: q.Scope, asOf: q.Start, transport: stripeTransport(func(*http.Request) (*http.Response, error) { t.Fatal("sent invalid request"); return nil, nil })}
	if _, err := s.Read(t.Context(), q, ""); err == nil {
		t.Fatal("accepted future window")
	}
	s.asOf = q.End
	for _, invalid := range []string{"pyr_z", "ch_sale:1772409600", "re_a:invalid", "re_a:1772323199", "re_a:1772582400"} {
		if _, err := s.Read(t.Context(), q, invalid); !errors.Is(err, ErrCursor) {
			t.Fatal(invalid, err)
		}
	}
	q.Scope.Tenant = "other"
	if _, err := s.Read(t.Context(), q, ""); err == nil {
		t.Fatal("accepted different tenant")
	}
}
