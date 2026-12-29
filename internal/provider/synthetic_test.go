package provider

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/living-metal/alnico/internal/contract"
)

func TestSynthetic(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/payout-17/request.json")
	if err != nil {
		t.Fatal(err)
	}
	q, err := contract.ParseRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 3, 8, 59, 59, 0, time.UTC)
	src, err := Load(os.DirFS("../../testdata/payout-17/provider"), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	src.DenyUntil = contract.Instant{Time: q.Start.Add(24 * time.Hour)}
	src.Limit = 1
	other := src.Records[0]
	other.ID = "rf_other"
	src.Records = append(src.Records, other)
	server := httptest.NewServer(src)
	defer server.Close()
	read := HTTP(server.URL)
	p, err := read(t.Context(), q, "")
	if err != nil || !p.VisibilityPending || len(p.Records) != 0 {
		t.Fatal(p, err)
	}
	now = now.Add(time.Second)
	p, err = read(t.Context(), q, "")
	if err != nil || p.VisibilityPending || len(p.Records) != 1 || p.Next == "" || !p.From.Equal(src.DenyUntil.Time) || q.End.Sub(p.AsOf.Time) != 15*time.Hour {
		t.Fatal(p, err)
	}
	p, err = read(t.Context(), q, p.Next)
	if err != nil || p.Next != "" || len(p.Records) != 1 || p.Records[0].ID != "rf_other" {
		t.Fatal(p, err)
	}
	now = q.End.Time
	p, err = read(t.Context(), q, "")
	if err != nil || !p.AsOf.Equal(q.End.Time) {
		t.Fatal(p, err)
	}
	src.Limit = 5
	for _, field := range []*string{&src.Records[1].Scope.Tenant, &src.Records[1].Scope.Account, &src.Records[1].Scope.Environment, &src.Records[1].Scope.Provider} {
		*field = "other"
		if p, err = read(t.Context(), q, ""); err == nil || len(p.Records) != 0 {
			t.Fatal("accepted wrong scope")
		}
		src.Records[1].Scope = q.Scope
	}
	src.Records[1].Amount = nil
	if p, err = read(t.Context(), q, ""); err == nil || len(p.Records) != 0 {
		t.Fatal("accepted malformed page")
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/expected.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 404 {
		t.Fatal("exposed answer file")
	}
}
