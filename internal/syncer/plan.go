// Package syncer coordinates refund scans and reviewed page writes.
package syncer

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/recovery"
	"github.com/living-metal/alnico/internal/store"
)

const MaxPlan = 4 << 20
const (
	planLegacy  = "plan/1" // Repeats the scope, kind and source on every webhook.
	planCompact = "plan/2" // Compact receipts, no ordering evidence for repeats.
	planVersion = "plan/3" // Also binds stale repeats to the approved page.
)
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
	Webhooks          []inventory.Row     `json:"webhooks,omitempty"` // plan/1 only
	Receipts          []Receipt           `json:"webhook_receipts,omitempty"`
	Digest            string              `json:"digest"`
}

// Receipt keeps the inventory webhook fields that the plan does not already
// fix. The index admits only refund webhooks in the reviewed scope.
type Receipt struct {
	ID            string `json:"record_id"`
	Amount        *int64 `json:"amount_minor"`
	Currency      string `json:"currency"`
	EventID       string `json:"provider_event_id"`
	ObservationID string `json:"observation_id,omitempty"`
}

func (r Receipt) row(s contract.Scope) inventory.Row {
	return inventory.Row{
		Record: contract.Record{Scope: s, Kind: "refund", ID: r.ID, Amount: r.Amount, Currency: r.Currency},
		Source: "webhook", EventID: r.EventID, ObservationID: r.ObservationID,
	}
}

// webhooks restores the full inventory rows from either plan version.
func (s Summary) webhooks(scope contract.Scope) []inventory.Row {
	rows := slices.Clone(s.Webhooks)
	for _, r := range s.Receipts {
		rows = append(rows, r.row(scope))
	}
	return rows
}

func normalized(q contract.Request) contract.Request {
	q.Start.Time, q.End.Time = q.Start.UTC(), q.End.UTC()
	return q
}

func connector(q contract.Request) string {
	if q.Scope.Provider == "stripe" {
		return provider.StripeProfile
	}
	return profile
}

func queryKey(q contract.Request) string { return connector(q) + "/" + contract.Digest(normalized(q)) }

// New plans store UTC bounds. Previously approved plans must keep advancing
// their original offset-specific checkpoint, including after a restart.
func (p Plan) checkpointKey() string { return p.Connector + "/" + contract.Digest(p.Query) }

func (e Engine) fingerprint() string {
	if e.Inventory == nil {
		return "omitted"
	}
	return contract.Digest(e.Inventory)
}
func (p Plan) digest() string { p.Digest = ""; return contract.Digest(p) }

func (e Engine) Check(p Plan, approved string) error {
	if p.ID == "" || (p.Version != planVersion && p.Version != planCompact && p.Version != planLegacy) || p.Connector != connector(p.Query) || len(p.Pages) == 0 || p.Checkpoint < 0 ||
		p.Query.Scope != e.DB.Scope || p.Query.Validate() != nil || p.Inventory != e.fingerprint() ||
		approved == "" || approved != p.Digest || approved != p.digest() {
		return ErrStale
	}
	return nil
}

func summarize(version string, page provider.Page, idx recovery.Index, inv *inventory.RefundIndex) Summary {
	s := Summary{VisibilityPending: page.VisibilityPending, From: page.From, AsOf: page.AsOf, Actions: []recovery.Decision{}}
	seen := map[string]bool{}
	for _, r := range page.Records {
		d := idx.Decide(inv, r.Record, r.RevisionKey(), r.ProviderRevision)
		if version != planVersion && d.Write == "repeat" {
			d.Relation = "" // Preserve the page digest of a previously approved plan.
		}
		s.Actions = append(s.Actions, d)
		seen[r.ID] = true
	}
	rows := inv.Webhooks(seen)
	if version == planLegacy {
		s.Webhooks = rows
	} else {
		for _, r := range rows {
			s.Receipts = append(s.Receipts, Receipt{r.ID, r.Amount, r.Currency, r.EventID, r.ObservationID})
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
	q = normalized(q)
	if q.Start.IsZero() || q.Start.Year() < 0 || q.End.Year() > 9999 {
		return Plan{}, errors.New("invalid UTC window")
	}
	if previous != "" {
		if err := e.checkRescan(ctx, q, previous); err != nil {
			return Plan{}, err
		}
	}
	pages, ids, err := e.readPages(ctx, q)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{RescanOf: previous, ID: rand.Text(), Version: planVersion, Connector: connector(q), Query: q, Inventory: e.fingerprint()}
	if e.Inventory != nil {
		coverage := e.Inventory.Coverage
		p.InventoryCoverage = &coverage
	}
	var idx recovery.Index
	err = e.DB.Within(ctx, true, func(tx pgx.Tx) error {
		var err error
		p.Checkpoint, err = store.Revision(ctx, tx, queryKey(q))
		if err != nil {
			return err
		}
		idx, err = store.Index(ctx, tx, ids)
		return err
	})
	if err != nil {
		return Plan{}, err
	}
	inv := e.Inventory.Refunds()
	var actions []recovery.Decision
	size := 0
	for _, page := range pages {
		summary := summarize(p.Version, page, idx, inv)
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
	}
	first := pages[0]
	p.Coverage = recovery.Coverage(q.Window, first.From, first.AsOf, !first.VisibilityPending)
	p.Unconfirmed = recovery.Unconfirmed(e.Inventory, actions)
	p.Digest = p.digest()
	b, err := json.Marshal(p)
	if err != nil {
		return Plan{}, err
	}
	if len(b)+1 > MaxPlan {
		if n := len(p.Unconfirmed); n > 0 {
			// A narrower window alone only makes this list longer.
			return Plan{}, fmt.Errorf("plan too large: %d inventory refunds not returned by the provider. Limit the inventory to the request window. If it still fails, narrow both", n)
		}
		return Plan{}, errors.New("plan too large: narrow the window")
	}
	return p, nil
}

// Runs never leave the expired state and their plans are immutable, so this
// check stays valid while the provider is read outside a transaction.
func (e Engine) checkRescan(ctx context.Context, q contract.Request, previous string) error {
	var old Plan
	err := e.DB.Within(ctx, true, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "select plan from alnico.runs where id=$1 and cursor_expired", previous).Scan(&old)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("expected an expired run in this scope")
	}
	if err != nil {
		return err
	}
	if old.Connector != connector(q) || old.Query.Scope != q.Scope || old.Query.Resource != q.Resource || old.Query.TimeField != q.TimeField || q.Start.After(old.Query.Start.Time) || q.End.Before(old.Query.End.Time) {
		return errors.New("rescan must include the entire expired window")
	}
	return nil
}

// Fetch before opening the database snapshot. Each action necessarily
// includes its ID and a 64-byte revision, even on a repeated page. The
// returned lookup IDs are distinct.
func (e Engine) readPages(ctx context.Context, q contract.Request) ([]provider.Page, []string, error) {
	cursor := ""
	visited, seen := map[string]bool{}, map[string]bool{}
	var pages []provider.Page
	var ids []string
	minSize := 0
	for {
		if visited[cursor] || len(visited) >= 1000 {
			return nil, nil, errors.New("cyclic or excessive pagination: check source and narrow the window")
		}
		visited[cursor] = true
		page, err := e.Read(ctx, q, cursor)
		if err != nil {
			return nil, nil, err
		}
		if err = page.Validate(q); err != nil {
			return nil, nil, err
		}
		if len(pages) > 0 && (page.VisibilityPending != pages[0].VisibilityPending || !page.From.Equal(pages[0].From.Time) || !page.AsOf.Equal(pages[0].AsOf.Time)) {
			return nil, nil, ErrStale
		}
		for i, r := range page.Records {
			if q.Scope.Provider == "stripe" && seen[r.ID] {
				return nil, nil, fmt.Errorf("page %d records[%d]: repeated refund ID", len(pages)+1, i)
			}
			minSize += len(r.ID) + 64
			if minSize > MaxPlan {
				return nil, nil, errors.New("plan too large: narrow the window")
			}
			if !seen[r.ID] {
				seen[r.ID] = true
				ids = append(ids, r.ID)
			}
		}
		pages = append(pages, page)
		cursor = page.Next
		if cursor == "" {
			return pages, ids, nil
		}
	}
}
