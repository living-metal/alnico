// Package provider exposes a bounded, read-only synthetic refund source.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/living-metal/alnico/internal/contract"
)

type Refund struct {
	contract.Record
	SaleID   string           `json:"sale_id"`
	Occurred contract.Instant `json:"occurred_at"`
}
type Page struct {
	From    contract.Instant `json:"available_from"`
	AsOf    contract.Instant `json:"as_of"`
	Records []Refund         `json:"records"`
	Next    string           `json:"next_cursor"`
}
type Reader func(context.Context, contract.Request, string) (Page, error)

func (p Page) Validate(q contract.Request) error {
	if p.AsOf.IsZero() || p.From.IsZero() || p.Records == nil || (p.Next != "" && len(p.Records) == 0) {
		return errors.New("invalid page bounds or records")
	}
	for i, r := range p.Records {
		if err := r.Validate(q.Scope); err != nil {
			return fmt.Errorf("records[%d].%w", i, err)
		}
		if r.Kind != q.Resource || r.SaleID == "" || !q.Contains(r.Occurred) || r.Occurred.Before(p.From.Time) || r.Occurred.After(p.AsOf.Time) {
			return fmt.Errorf("records[%d]: invalid refund or window", i)
		}
	}
	return nil
}

type Synthetic struct {
	Now                  func() time.Time
	VisibleAt, DenyUntil contract.Instant
	Records              []Refund
	Limit                int
}

func Load(dir fs.FS, now func() time.Time) (*Synthetic, error) {
	b, err := fs.ReadFile(dir, "visible.json")
	if err != nil {
		return nil, err
	}
	var p Page
	if err = contract.Decode(b, &p); err != nil || p.AsOf.IsZero() || p.Records == nil || p.Next != "" {
		return nil, errors.New("invalid synthetic snapshot")
	}
	return &Synthetic{Now: now, VisibleAt: p.AsOf, Records: p.Records, Limit: 100}, nil
}

func (s *Synthetic) Read(_ context.Context, q contract.Request, cursor string) (Page, error) {
	if err := q.Validate(); err != nil {
		return Page{}, err
	}
	if q.Scope.Provider != "synthetic" || q.Scope.Environment != "test" || s.Limit < 1 {
		return Page{}, errors.New("unsupported synthetic profile")
	}
	p := Page{From: q.Start, AsOf: contract.Instant{Time: s.Now().UTC()}, Records: []Refund{}}
	if s.DenyUntil.After(p.From.Time) {
		p.From = s.DenyUntil
	}
	if !p.AsOf.Before(s.VisibleAt.Time) {
		for _, r := range s.Records {
			if r.Scope != q.Scope || r.Occurred.IsZero() {
				return Page{}, errors.New("invalid snapshot scope or time")
			}
			if q.Contains(r.Occurred) && !r.Occurred.Before(p.From.Time) {
				p.Records = append(p.Records, r)
			}
		}
	}
	start := 0
	if cursor != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(cursor, "page-"))
		if err != nil || cursor != "page-"+strconv.Itoa(n) || n <= 0 || n >= len(p.Records) {
			return Page{}, errors.New("invalid cursor")
		}
		start = n
	}
	end := len(p.Records)
	if end-start > s.Limit {
		end = start + s.Limit
		p.Next = "page-" + strconv.Itoa(end)
	}
	p.Records = p.Records[start:end]
	if err := p.Validate(q); err != nil {
		return Page{}, err
	}
	return p, nil
}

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
		w.WriteHeader(422)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(p)
}

// HTTP connects to a local synthetic server. Credentials and redirects are unsupported.
func HTTP(origin string) Reader {
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, q contract.Request, cursor string) (Page, error) {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Path != "" {
			return Page{}, errors.New("expected local synthetic provider")
		}
		raw, err := json.Marshal(q)
		if err != nil {
			return Page{}, err
		}
		u.Path = "/refunds"
		u.RawQuery = url.Values{"query": {string(raw)}, "cursor": {cursor}}.Encode()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return Page{}, errors.New("invalid provider request")
		}
		resp, err := client.Do(req)
		if err != nil {
			return Page{}, errors.New("provider unavailable")
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != 200 {
			return Page{}, fmt.Errorf("provider returned HTTP %d", resp.StatusCode)
		}
		const limit = 1 << 20
		b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		var p Page
		if err != nil || len(b) > limit || contract.Decode(b, &p) != nil {
			return Page{}, errors.New("malformed provider response")
		}
		if err = p.Validate(q); err != nil {
			return Page{}, err
		}
		return p, nil
	}
}
