package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/syncer"
)

// This transport never delegates to a network client.
type stripeFixture struct{ status string }

func (s *stripeFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"object":"account","id":"acct_demo"}`
	if r.URL.Path != "/v1/account" {
		if r.URL.Path != "/v1/refunds" || r.Method != "GET" {
			return nil, errUsage
		}
		rows := ""
		if r.URL.Query().Get("created[gte]") == "1772323200" {
			rows = `{"id":"re_old","object":"refund","charge":"ch_old","created":1772323200,"amount":500,"currency":"usd","status":"` + s.status + `","balance_transaction":"txn_old"}`
		}
		body = `{"object":"list","url":"/v1/refunds","data":[` + rows + `],"has_more":false}`
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestStripeCreationWindow(t *testing.T) {
	dsn := os.Getenv("ALNICO_TEST_DATABASE_URL")
	if dsn == "" {
		if os.Getenv("ALNICO_REQUIRE_DB") == "1" {
			t.Fatal("test database required")
		}
		t.Skip("set ALNICO_TEST_DATABASE_URL")
	}
	t.Setenv("ALNICO_DATABASE_URL", dsn)
	t.Setenv("ALNICO_STRIPE_TEST_KEY", "rk_test_fixture")
	raw, err := os.ReadFile("../../testdata/stripe/request.json")
	if err != nil {
		t.Fatal(err)
	}
	q, err := contract.ParseRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	q.Scope.Tenant = rand.Text()
	scope, _ := json.Marshal(q.Scope)
	t.Setenv("ALNICO_SCOPE", string(scope))
	transport := &stripeFixture{status: "pending"}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	defer func() { http.DefaultTransport = original }()
	partial := func(args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag); code != 3 || strings.Contains(out.String()+diag.String(), "rk_test_") {
			t.Fatal(code, diag.String())
		}
		return out.Bytes()
	}
	scan := func(req contract.Request) []syncer.Observation {
		t.Helper()
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		b, _ := json.Marshal(req)
		if err = root.WriteFile("request", b, 0600); err != nil {
			t.Fatal(err)
		}
		preview := partial("sync", "--stripe-test", "--preview", "--request", dir+"/request", "--plan-out", dir+"/plan")
		var plan syncer.Plan
		if json.Unmarshal(preview, &plan) != nil || plan.Connector != provider.StripeProfile || len(plan.Coverage) != 1 || plan.Coverage[0].Status != "unknown" {
			t.Fatal(string(preview))
		}
		applied := partial("sync", "--stripe-test", "--apply", dir+"/plan", "--expect-digest", plan.Digest)
		resumed := partial("sync", "--stripe-test", "--resume", plan.ID, "--plan", dir+"/plan")
		exported := partial("export", "--run", plan.ID, "--out", dir+"/out")
		if !bytes.Equal(applied, resumed) || !bytes.Equal(applied, exported) {
			t.Fatal("unstable report")
		}
		b, err = root.ReadFile("out/manifest.json")
		var m syncer.Manifest
		if err != nil || json.Unmarshal(b, &m) != nil || m.Connector != provider.StripeProfile || !m.Partial {
			t.Fatal(err, string(b))
		}
		b, err = root.ReadFile("out/observations.json")
		var obs []syncer.Observation
		if err != nil || json.Unmarshal(b, &obs) != nil {
			t.Fatal(err)
		}
		return obs
	}
	first := scan(q)
	if len(first) != 1 || first[0].Status != "pending" || first[0].EventID != nil || first[0].Channel != "provider_api" {
		t.Fatal(first)
	}
	transport.status = "succeeded"
	narrow := q
	narrow.Start.Time = narrow.Start.AddDate(0, 0, 1)
	if got := scan(narrow); len(got) != 0 {
		t.Fatal(got)
	}
	wider := scan(q)
	if len(wider) != 2 || wider[0].Status == wider[1].Status || wider[0].Action == wider[1].Action {
		t.Fatal(wider)
	}
}
