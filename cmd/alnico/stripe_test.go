package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/syncer"
)

// This transport never delegates to a network client.
type stripeFixture struct {
	account  string
	calls    int
	lastRead time.Time
	status   string
	pages    map[string]string
	cursors  []string
}

func (s *stripeFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	s.calls++
	body := `{"object":"account","id":"` + s.account + `"}`
	if r.URL.Path != "/v1/account" {
		if r.URL.Path != "/v1/refunds" || r.Method != "GET" {
			return nil, errUsage
		}
		s.lastRead = time.Now()
		if s.pages != nil {
			cursor := r.URL.Query().Get("starting_after")
			s.cursors = append(s.cursors, cursor)
			page, ok := s.pages[cursor]
			if !ok {
				return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(page))}, nil
		}
		rows := ""
		if r.URL.Query().Get("created[gte]") == "1772323200" {
			rows = `{"id":"re_old","object":"refund","charge":"ch_old","created":1772323200,"amount":500,"currency":"usd","status":"` + s.status + `","balance_transaction":"txn_old"}`
		}
		body = `{"object":"list","url":"/v1/refunds","data":[` + rows + `],"has_more":false}`
	}
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func setupStripe(t *testing.T) (contract.Request, *stripeFixture) {
	t.Helper()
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
	transport := &stripeFixture{account: q.Scope.Account, status: "pending"}
	original := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = original })
	return q, transport
}

func stripePartial(t *testing.T) func(...string) []byte {
	t.Helper()
	return func(args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		if code := run(args, &out, &diag); code != 3 || strings.Contains(out.String()+diag.String(), "rk_test_") {
			t.Fatal(code, diag.String())
		}
		return out.Bytes()
	}
}

func TestStripeAccountMismatch(t *testing.T) {
	q, transport := setupStripe(t)
	transport.account = "acct_other"
	dir := t.TempDir()
	b, _ := json.Marshal(q)
	if err := os.WriteFile(dir+"/request", b, 0600); err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	code := run([]string{"sync", "--stripe-test", "--preview", "--request", dir + "/request", "--plan-out", dir + "/plan"}, io.Discard, &diag)
	if code != 2 || !strings.Contains(diag.String(), "unexpected Stripe account") || transport.calls != 1 || !transport.lastRead.IsZero() {
		t.Fatal(code, diag.String(), transport.calls, transport.lastRead)
	}
}

func TestExportFailures(t *testing.T) {
	setupStripe(t)
	dir := t.TempDir()
	export := func(want int, message string) {
		t.Helper()
		var out, diag bytes.Buffer
		code := run([]string{"export", "--run", "missing", "--out", dir + "/out"}, &out, &diag)
		if code != want || out.Len() != 0 || !strings.Contains(diag.String(), message) {
			t.Fatal(code, out.String(), diag.String())
		}
	}
	export(2, "run not found in this scope")
	dsn := os.Getenv("ALNICO_DATABASE_URL")
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	t.Setenv("ALNICO_DATABASE_URL", dsn+separator+"statement_timeout=200")
	// Export waits for every open serializable writer, so it must time out.
	writer, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Close(context.Background()) }()
	if _, err = writer.Exec(t.Context(), "begin isolation level serializable; select 1"); err != nil {
		t.Fatal(err)
	}
	export(5, "repeat this command")
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Run each failure through the CLI. A retry must be safe and leave no plan.
func TestRetryableFailures(t *testing.T) {
	q, transport := setupStripe(t)
	dsn, err := url.Parse(os.Getenv("ALNICO_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	withParam := func(key, value string) string {
		u := *dsn
		params := u.Query()
		params.Set(key, value)
		u.RawQuery = params.Encode()
		return u.String()
	}
	client := rand.Text() // Terminate only this test's connection.
	for _, tc := range []struct {
		name, dsn, stderr string
		code              int
		fail              transportFunc
	}{
		{"provider outage", dsn.String(), "provider unavailable", 5, func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: make(http.Header), Body: http.NoBody}, nil
		}},
		{"dropped connection", withParam("application_name", client), "database unavailable", 5, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v1/refunds" {
				admin, err := pgx.Connect(r.Context(), dsn.String())
				if err != nil {
					return nil, err
				}
				_, err = admin.Exec(r.Context(), "select pg_terminate_backend(pid) from pg_stat_activity where application_name=$1", client)
				if closeErr := admin.Close(r.Context()); err != nil || closeErr != nil {
					return nil, errors.Join(err, closeErr)
				}
			}
			return transport.RoundTrip(r)
		}},
		{"missing migrations", withParam("dbname", "postgres"), "SQLSTATE", 2, transport.RoundTrip},
		{"unknown database", withParam("dbname", "alnico_missing"), "check ALNICO_DATABASE_URL", 2, transport.RoundTrip},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ALNICO_DATABASE_URL", tc.dsn)
			http.DefaultTransport = tc.fail
			dir := t.TempDir()
			b, _ := json.Marshal(q)
			if err := os.WriteFile(dir+"/request", b, 0600); err != nil {
				t.Fatal(err)
			}
			var out, diag bytes.Buffer
			code := run([]string{"sync", "--stripe-test", "--preview", "--request", dir + "/request", "--plan-out", dir + "/plan"}, &out, &diag)
			if code != tc.code || out.Len() != 0 || !strings.Contains(diag.String(), tc.stderr) {
				t.Fatal(code, out.String(), diag.String())
			}
			if _, err := os.Stat(dir + "/plan"); !os.IsNotExist(err) {
				t.Fatal("failed preview left a plan", err)
			}
		})
	}
}

func TestStripeCreationWindow(t *testing.T) {
	q, transport := setupStripe(t)
	partial := stripePartial(t)
	scan := func(req contract.Request, wantNext string) []syncer.Observation {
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
		var report syncer.Report
		if json.Unmarshal(applied, &report) != nil || !report.Complete || report.Next != wantNext {
			t.Fatal(string(applied))
		}
		applyRead := transport.lastRead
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
		for _, name := range []string{"payouts.json", "beryl.json"} {
			if _, present := m.Files[name]; present {
				t.Fatal("unrequested file in manifest", name)
			}
			if _, err := root.Stat("out/" + name); !os.IsNotExist(err) {
				t.Fatal("unexpected export", name, err)
			}
		}
		b, err = root.ReadFile("out/observations.json")
		var obs []syncer.Observation
		if err != nil || json.Unmarshal(b, &obs) != nil {
			t.Fatal(err)
		}
		for _, o := range obs {
			if o.Status == transport.status && o.Observed.Before(applyRead) {
				t.Fatal("expected observation time from the apply read", o.Observed, applyRead)
			}
		}
		return obs
	}
	first := scan(q, "export and review unknown coverage")
	if len(first) != 1 || first[0].Status != "pending" || first[0].EventID != nil || first[0].Channel != "provider_api" {
		t.Fatal(first)
	}
	transport.status = "succeeded"
	narrow := q
	narrow.Start.Time = narrow.Start.AddDate(0, 0, 1)
	if got := scan(narrow, "export and review unknown coverage"); len(got) != 0 {
		t.Fatal(got)
	}
	wider := scan(q, "review conflicts, then export")
	if len(wider) != 2 || wider[0].Status == wider[1].Status || wider[0].Action == wider[1].Action || !wider[0].Conflict || !wider[1].Conflict {
		t.Fatal(wider)
	}
}

func TestStripeResumeAndPayoutExport(t *testing.T) {
	q, transport := setupStripe(t)
	partial := stripePartial(t)
	fixture := func(name string) string {
		t.Helper()
		b, err := fs.ReadFile(os.DirFS("../../testdata/stripe"), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	for _, name := range []string{"request.json", "payout.csv", "payout.csv.json"} {
		contents := strings.ReplaceAll(fixture(name), "tenant_demo", q.Scope.Tenant)
		if err := root.WriteFile(name, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	first, last := fixture("first.json"), fixture("last.json")
	previewArgs := []string{"sync", "--stripe-test", "--preview", "--request", dir + "/request.json", "--plan-out", dir + "/plan"}
	for _, tc := range []struct{ first, last, location string }{
		{strings.Replace(first, "pyr_z", "re_new", 1), last, "page 1 records[1]"},
		{first, strings.Replace(last, "re_a", "pyr_z", 1), "page 2 records[0]"},
		{first, strings.Replace(last, "re_a", "re_new", 1), "page 2 records[0]"},
	} {
		transport.pages = map[string]string{"": tc.first, "pyr_z": tc.last}
		var rejected bytes.Buffer
		if code := run(previewArgs, io.Discard, &rejected); code != 2 || !strings.Contains(rejected.String(), tc.location+": repeated refund ID") {
			t.Fatal(tc.location, code, rejected.String())
		}
	}
	transport.pages = map[string]string{"": first, "pyr_z": last}
	preview := partial(previewArgs...)
	var plan syncer.Plan
	if json.Unmarshal(preview, &plan) != nil || len(plan.Pages) != 2 || plan.Checkpoint != 0 {
		t.Fatal(string(preview))
	}

	// Lose access on the second page, between two refunds created in the same second.
	delete(transport.pages, "pyr_z")
	var out, diag bytes.Buffer
	code := run([]string{"sync", "--stripe-test", "--apply", dir + "/plan", "--expect-digest", plan.Digest}, &out, &diag)
	var stopped syncer.Report
	if code != 2 || json.Unmarshal(out.Bytes(), &stopped) != nil || stopped.Pages != 1 || stopped.Imports != 2 || stopped.Checkpoint != 1 || stopped.Complete {
		t.Fatal(code, out.String(), diag.String())
	}

	// A duplicate introduced after preview must fail the approved page check.
	resumeArgs := []string{"sync", "--stripe-test", "--resume", plan.ID, "--plan", dir + "/plan"}
	transport.pages["pyr_z"] = strings.Replace(last, "re_a", "pyr_z", 1)
	out.Reset()
	diag.Reset()
	var stale syncer.Report
	if code := run(resumeArgs, &out, &diag); code != 4 || !strings.Contains(diag.String(), "stale plan") || json.Unmarshal(out.Bytes(), &stale) != nil || stale.Checkpoint != stopped.Checkpoint || stale.Pages != stopped.Pages {
		t.Fatal(code, out.String(), diag.String())
	}

	transport.cursors = nil
	transport.pages["pyr_z"] = last
	resumed := partial(resumeArgs...)
	var report syncer.Report
	if !slices.Equal(transport.cursors, []string{"pyr_z"}) || json.Unmarshal(resumed, &report) != nil || !report.Complete || report.Pages != 2 || report.Checkpoint != 2 || report.Imports != 4 || report.Repeats != 0 {
		t.Fatal(transport.cursors, string(resumed))
	}

	calls := transport.calls
	t.Setenv("ALNICO_STRIPE_TEST_KEY", "")
	offline := partial(resumeArgs...)
	if !bytes.Equal(resumed, offline) || transport.calls != calls {
		t.Fatal("finished resume contacted Stripe or changed report")
	}
	exported := partial("export", "--run", plan.ID, "--out", dir+"/out", "--payout-report", dir+"/payout.csv", "--beryl")
	if !bytes.Equal(resumed, exported) {
		t.Fatal("export changed the recovery report")
	}
	b, err := root.ReadFile("out/beryl.json")
	type ref struct{ Namespace, ID string }
	var observations []struct {
		References []ref                              `json:"references"`
		Extensions map[string]struct{ Status string } `json:"extensions"`
		Source     struct {
			ID string `json:"record_id"`
		} `json:"source"`
	}
	if err != nil || json.Unmarshal(b, &observations) != nil || len(observations) != 2 || observations[0].Source.ID != "pyr_z" || observations[1].Source.ID != "re_a" {
		t.Fatal(err, string(b))
	}
	for i, want := range [][]ref{
		{{"provider.sale", "py_sale"}, {"provider.balance_transaction", "txn_z"}},
		{{"provider.sale", "ch_sale"}, {"provider.balance_transaction", "txn_a"}},
	} {
		if !slices.Equal(observations[i].References, want) || observations[i].Extensions["alnico"].Status != "succeeded" {
			t.Fatal("missing Stripe evidence", observations[i])
		}
	}
	b, err = root.ReadFile("out/payouts.json")
	var evidence syncer.PayoutEvidence
	if err != nil || json.Unmarshal(b, &evidence) != nil || len(evidence.Links) != 4 {
		t.Fatal(err, string(b))
	}
	assigned := 0
	for _, link := range evidence.Links {
		if link.RefundID == "re_a" {
			if link.Status != "assigned" || link.PayoutID != "po_demo" || link.Transaction != "txn_a" {
				t.Fatal(link)
			}
			assigned++
		} else if link.Status != "unknown" || link.PayoutID != "" {
			t.Fatal(link)
		}
	}
	if assigned != 1 {
		t.Fatal(evidence.Links)
	}

	// A checksum mismatch must stop the entire export before it creates any files.
	if err := root.WriteFile("payout.csv", []byte(fixture("payout.csv")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	diag.Reset()
	code = run([]string{"export", "--run", plan.ID, "--out", dir + "/bad", "--payout-report", dir + "/payout.csv"}, io.Discard, &diag)
	if code != 2 || !strings.Contains(diag.String(), "checksum") {
		t.Fatal(code, diag.String())
	}
	if _, err := root.Stat("bad"); !os.IsNotExist(err) {
		t.Fatal("created export for rejected report", err)
	}
}

func TestStripeRejectsSyntheticFlags(t *testing.T) {
	t.Setenv("ALNICO_SCOPE", "")
	for _, flag := range []string{"--provider-dir", "--as-of", "--deny-until"} {
		args := []string{"--stripe-test", flag, "2026-03-04T00:00:00Z"}
		if err := syncCommand(t.Context(), args, io.Discard); !errors.Is(err, errUsage) {
			t.Fatal(flag, err)
		}
	}
}

func TestStripeProviderSelection(t *testing.T) {
	t.Setenv("ALNICO_DATABASE_URL", "")
	for _, tc := range []struct {
		request string
		flags   []string
	}{
		{"stripe", []string{"--provider-dir", "unused"}},
		{"payout-17", []string{"--stripe-test"}},
	} {
		request := "../../testdata/" + tc.request + "/request.json"
		raw, err := fs.ReadFile(os.DirFS("../../testdata"), tc.request+"/request.json")
		if err != nil {
			t.Fatal(err)
		}
		q, err := contract.ParseRequest(raw)
		if err != nil {
			t.Fatal(err)
		}
		scope, _ := json.Marshal(q.Scope)
		t.Setenv("ALNICO_SCOPE", string(scope))
		var diag bytes.Buffer
		args := append([]string{"sync", "--preview", "--request", request, "--plan-out", t.TempDir() + "/plan"}, tc.flags...)
		if code := run(args, io.Discard, &diag); code != 2 || !strings.Contains(diag.String(), "does not match the selected provider") {
			t.Fatal(tc.request, code, diag.String())
		}
	}
}
