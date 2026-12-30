package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/living-metal/alnico/internal/contract"
)

// ServeHTTP implements only the synthetic refund endpoint.
func (s *Synthetic) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" || r.URL.Path != "/refunds" {
		http.NotFound(w, r)
		return
	}
	q, err := contract.ParseRequest([]byte(r.URL.Query().Get("query")))
	if err != nil {
		w.WriteHeader(400)
		return
	}
	p, err := s.Read(r.Context(), q, r.URL.Query().Get("cursor"))
	if err != nil {
		if errors.Is(err, ErrCursor) {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(422)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(p)
}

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

	read := func(ctx context.Context, q contract.Request, cursor string) (Page, error) {
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		args := url.Values{"query": {string(raw)}, "cursor": {cursor}}
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/refunds?"+args.Encode(), nil)
		rec := httptest.NewRecorder()
		src.ServeHTTP(rec, req)
		if rec.Code == http.StatusGone {
			return Page{}, ErrCursor
		}
		if rec.Code != http.StatusOK {
			return Page{}, errPage
		}
		var page Page
		if err := contract.Decode(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page, nil
	}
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
	if _, err = read(t.Context(), q, "invalid"); !errors.Is(err, ErrCursor) {
		t.Fatal(err)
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
	rec := httptest.NewRecorder()
	src.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/expected.json", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatal("exposed answer file")
	}
}
