// Package provider exposes a bounded, read-only refund source.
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
	BalanceTransaction string `json:"balance_transaction_id,omitempty"`
	contract.Record
	Status           string           `json:"status,omitempty"`
	ProviderRevision int64            `json:"provider_revision,omitempty"`
	SaleID           string           `json:"sale_id"`
	Occurred         contract.Instant `json:"occurred_at"`
}

// RevisionKey compares instants in UTC. The observation retains the source offset.
func (r Refund) RevisionKey() string {
	r.Occurred.Time = r.Occurred.UTC()
	return contract.Digest(r)
}

type Page struct {
	Received          contract.Instant `json:"-"` // Local receipt time, independent of the reviewed coverage bound.
	VisibilityPending bool             `json:"visibility_pending,omitempty"`
	From              contract.Instant `json:"available_from"`
	AsOf              contract.Instant `json:"as_of"`
	Records           []Refund         `json:"records"`
	Next              string           `json:"next_cursor"`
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
		if r.ProviderRevision < 0 || r.Kind != q.Resource || r.SaleID == "" || !q.Contains(r.Occurred) || r.Occurred.Before(p.From.Time) || r.Occurred.After(p.AsOf.Time) {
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
	p.VisibilityPending = p.AsOf.Before(s.VisibleAt.Time)
	start := 0
	if cursor != "" {
		if p.VisibilityPending {
			return Page{}, errors.New("source visibility decreased: verify the clock and preview again")
		}
		n, err := strconv.Atoi(strings.TrimPrefix(cursor, "page-"))
		if err != nil || cursor != "page-"+strconv.Itoa(n) || n <= 0 {
			return Page{}, ErrCursor
		}
		start = n
	}
	// Keep only the requested page in memory. Still check scope and time
	// across the snapshot before reporting coverage.
	matched := 0
	if !p.VisibilityPending {
		for _, r := range s.Records {
			if r.Scope != q.Scope || r.Occurred.IsZero() {
				return Page{}, errors.New("invalid snapshot scope or time")
			}
			if !q.Contains(r.Occurred) || r.Occurred.Before(p.From.Time) {
				continue
			}
			if matched >= start && len(p.Records) < s.Limit {
				p.Records = append(p.Records, r)
			}
			matched++
		}
	}
	// A shorter snapshot must not expire the durable run.
	if start > 0 && start >= matched {
		return Page{}, ErrSnapshot
	}
	if end := start + len(p.Records); end < matched {
		p.Next = "page-" + strconv.Itoa(end)
	}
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

// HTTP connects to a local synthetic server. Credentials and redirects are unsupported.
func HTTP(origin string) Reader {
	return httpReader(origin, 5*time.Second, 12*time.Second)
}

var ErrSnapshot = errors.New("snapshot changed: check --provider-dir and resume with the reviewed source")
var ErrCursor = errors.New("invalid or expired cursor: preview a new window with overlap")

func httpReader(origin string, timeout, budget time.Duration) Reader {
	client := http.Client{Timeout: timeout, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
		b, err := getPage(req, &client, budget, true)
		if err != nil {
			return Page{}, err
		}
		var p Page
		if contract.Decode(b, &p) != nil || p.Validate(q) != nil {
			return Page{}, errPage
		}
		return p, nil
	}
}

var errPage = errors.New("invalid provider page: check source and preview again")

func getPage(req *http.Request, client *http.Client, budget time.Duration, synthetic bool) ([]byte, error) {
	ctx, cancel := context.WithTimeout(req.Context(), budget)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for attempt := range 3 {
		body, delay, err := fetch(req.Clone(ctx), client, synthetic)
		if err == nil || delay < 0 || attempt == 2 || delay >= time.Until(deadline) {
			return body, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
	return nil, errUnavailable
}

var errUnavailable = errors.New("provider unavailable: retry from the safe checkpoint")

// A negative delay marks a permanent failure. Never forward a transport
// error to the operator: the request URL contains the opaque cursor.
func fetch(req *http.Request, client *http.Client, synthetic bool) ([]byte, time.Duration, error) {
	const backoff = 100 * time.Millisecond
	resp, err := client.Do(req)
	if err != nil {
		return nil, backoff, errUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, -1, errors.New("provider denied access: check credentials and read permissions")
	case http.StatusGone:
		if !synthetic {
			return nil, -1, errPage
		}
		return nil, -1, ErrCursor
	case 408, 429, 500, 502, 503, 504:
		delay := backoff
		if hint := resp.Header.Get("Retry-After"); hint != "" {
			if seconds, err := strconv.ParseUint(hint, 10, 32); err == nil {
				delay = time.Duration(seconds) * time.Second
			} else if when, err := http.ParseTime(hint); err == nil {
				delay = max(0, time.Until(when))
			} else {
				delay = -1
			}
		}
		return nil, delay, fmt.Errorf("HTTP %d: %w", resp.StatusCode, errUnavailable)
	default:
		return nil, -1, fmt.Errorf("provider returned HTTP %d: check request and preview again", resp.StatusCode)
	}
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, backoff, errUnavailable
	}
	if len(b) > limit {
		return nil, -1, errPage
	}
	return b, 0, nil
}
