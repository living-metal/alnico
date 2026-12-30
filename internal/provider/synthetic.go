// Package provider exposes a bounded, read-only refund source.
package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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

var ErrSnapshot = errors.New("snapshot changed: check --provider-dir and resume with the reviewed source")
var ErrCursor = errors.New("invalid or expired cursor: preview a new window with overlap")
