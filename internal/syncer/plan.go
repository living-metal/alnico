// Package syncer coordinates synthetic refund scans and reviewed page writes.
package syncer

import (
	"context"
	"crypto/rand"

	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/recovery"
	"github.com/living-metal/alnico/internal/store"
)

const MaxPlan = 4 << 20
const profile = "synthetic-refunds/1"

var ErrStale = errors.New("stale plan: preview again")

type Engine struct {
	DB        store.DB
	Inventory *inventory.File
	Read      provider.Reader
}

type Plan struct {
	InventoryCoverage *inventory.Coverage `json:"inventory_coverage,omitempty"`
	RescanOf          string              `json:"rescan_of,omitempty"`
	ID                string              `json:"plan_id"`
	Version           string              `json:"version"`
	Connector         string              `json:"connector"`
	Query             contract.Request    `json:"query"`
	Inventory         string              `json:"inventory"`
	Checkpoint        int64               `json:"checkpoint"`
	Pages             []Summary           `json:"pages"`
	Coverage          []recovery.Interval `json:"coverage"`
	Unconfirmed       []string            `json:"unconfirmed"`
	Digest            string              `json:"digest"`
}
type Summary struct {
	VisibilityPending bool                `json:"visibility_pending,omitempty"`
	From              contract.Instant    `json:"available_from"`
	AsOf              contract.Instant    `json:"as_of"`
	Actions           []recovery.Decision `json:"actions"`
	Webhooks          []inventory.Row     `json:"webhooks,omitempty"`
	Digest            string              `json:"digest"`
}

func queryKey(q contract.Request) string { return profile + "/" + contract.Digest(q) }
func (e Engine) fingerprint() string {
	if e.Inventory == nil {
		return "omitted"
	}
	return contract.Digest(e.Inventory)
}
func (p Plan) digest() string { p.Digest = ""; return contract.Digest(p) }

func (e Engine) Check(p Plan, approved string) error {
	if p.ID == "" || p.Version != "plan/1" || p.Connector != profile || len(p.Pages) == 0 || p.Checkpoint < 0 ||
		p.Query.Scope != e.DB.Scope || p.Query.Validate() != nil || p.Inventory != e.fingerprint() ||
		approved == "" || approved != p.Digest || approved != p.digest() {
		return ErrStale
	}
	return nil
}

func (e Engine) summarize(page provider.Page, idx recovery.Index) Summary {
	s := Summary{VisibilityPending: page.VisibilityPending, From: page.From, AsOf: page.AsOf, Actions: []recovery.Decision{}}
	seen := map[string]bool{}
	for _, r := range page.Records {
		s.Actions = append(s.Actions, idx.Decide(e.Inventory, r.Record, r.RevisionKey(), r.ProviderRevision))
		seen[r.ID] = true
	}
	if e.Inventory != nil {
		for _, row := range e.Inventory.Rows {
			if row.Source == "webhook" && row.Kind == "refund" && row.Scope == e.DB.Scope && seen[row.ID] {
				s.Webhooks = append(s.Webhooks, row)
			}
		}
	}
	// Bind continuation without persisting the cursor in the review file.
	s.Digest = s.digest(page.Next)
	return s
}

func (s Summary) digest(cursor string) string {
	s.Digest = ""
	return contract.Digest(struct {
		Summary Summary
		Next    string
	}{s, cursor})
}

func (e Engine) Preview(ctx context.Context, q contract.Request) (Plan, error) {
	return e.PreviewRescan(ctx, q, "")
}

// PreviewRescan starts at the beginning of a new window. An expired page
// gives no narrower time guarantee, so overlap the entire unproven window.
func (e Engine) PreviewRescan(ctx context.Context, q contract.Request, previous string) (Plan, error) {
	if err := q.Validate(); err != nil {
		return Plan{}, err
	}
	if q.Scope != e.DB.Scope || (e.Inventory != nil && e.Inventory.Scope != q.Scope) {
		return Plan{}, errors.New("scope mismatch")
	}
	p := Plan{RescanOf: previous, ID: rand.Text(), Version: "plan/1", Connector: profile, Query: q, Inventory: e.fingerprint()}
	if e.Inventory != nil {
		coverage := e.Inventory.Coverage
		p.InventoryCoverage = &coverage
	}
	var idx recovery.Index
	err := e.DB.Within(ctx, true, func(tx pgx.Tx) error {
		if previous != "" {
			var old Plan
			if err := tx.QueryRow(ctx, "select plan from alnico.runs where id=$1 and cursor_expired", previous).Scan(&old); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return errors.New("expected an expired run in this scope")
				}
				return err
			}
			if old.Query.Scope != q.Scope || old.Query.Resource != q.Resource || old.Query.TimeField != q.TimeField || q.Start.After(old.Query.Start.Time) || q.End.Before(old.Query.End.Time) {
				return errors.New("rescan must include the entire expired window")
			}
		}
		var err error
		p.Checkpoint, err = store.Revision(ctx, tx, queryKey(q))
		if err != nil {
			return err
		}
		idx, err = store.Index(ctx, tx, nil)
		return err
	})
	if err != nil {
		return Plan{}, err
	}
	cursor := ""
	visited := map[string]bool{}
	var actions []recovery.Decision
	size := 0
	for {
		if visited[cursor] || len(visited) >= 1000 {
			return Plan{}, errors.New("cyclic or excessive pagination: check source and narrow the window")
		}
		visited[cursor] = true
		page, err := e.Read(ctx, q, cursor)
		if err != nil {
			return Plan{}, err
		}
		if err = page.Validate(q); err != nil {
			return Plan{}, err
		}
		if len(p.Pages) > 0 && (page.VisibilityPending != p.Pages[0].VisibilityPending || !page.From.Equal(p.Pages[0].From.Time) || !page.AsOf.Equal(p.Pages[0].AsOf.Time)) {
			return Plan{}, ErrStale
		}
		summary := e.summarize(page, idx)
		b, err := json.Marshal(summary)
		if err != nil {
			return Plan{}, err
		}
		size += len(b)
		if size > MaxPlan {
			return Plan{}, errors.New("plan too large: narrow the window")
		}
		actions = append(actions, summary.Actions...)
		p.Pages = append(p.Pages, summary)
		cursor = page.Next
		if cursor == "" {
			p.Coverage = recovery.Coverage(q.Window, page.From, page.AsOf, !page.VisibilityPending)
			break
		}
	}
	p.Unconfirmed = recovery.Unconfirmed(e.Inventory, actions)
	p.Digest = p.digest()
	b, err := json.Marshal(p)
	if err != nil || len(b)+1 > MaxPlan {
		return Plan{}, errors.New("plan too large: narrow the window")
	}
	return p, nil
}
