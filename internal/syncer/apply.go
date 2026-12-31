package syncer

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/recovery"
	"github.com/living-metal/alnico/internal/store"
)

type Report struct {
	InventoryCoverage *inventory.Coverage `json:"inventory_coverage,omitempty"`
	RescanOf          string              `json:"rescan_of,omitempty"`
	CommitUnknown     bool                `json:"commit_unknown,omitempty"`
	Version           string              `json:"schema_version"`
	Deliveries        int                 `json:"deliveries"`
	ID                string              `json:"run_id"`
	Query             contract.Request    `json:"query"`
	Digest            string              `json:"plan_digest"`
	AsOf              contract.Instant    `json:"as_of"`
	Checkpoint        int64               `json:"checkpoint"`
	Pages             int                 `json:"committed_pages"`
	Complete          bool                `json:"traversal_complete"`
	Imports           int                 `json:"imports"`
	Repeats           int                 `json:"repeats"`
	Inventory         map[string]int      `json:"inventory_counts"`
	Webhooks          []inventory.Row     `json:"webhooks,omitempty"`
	Conflicts         []string            `json:"conflicts"`
	Coverage          []recovery.Interval `json:"coverage"`
	Unconfirmed       []string            `json:"unconfirmed"`
	Next              string              `json:"next_step"`
}

func (r Report) Partial() bool {
	if !r.Complete || len(r.Conflicts) > 0 {
		return true
	}
	for _, i := range r.Coverage {
		if i.Status != "covered" {
			return true
		}
	}
	return false
}

// Partial predicts the command result if every reviewed page commits.
func (p Plan) Partial() bool { return p.report(len(p.Pages)).Partial() }

func (p Plan) report(n int) Report {
	first := p.Pages[0]
	r := Report{InventoryCoverage: p.InventoryCoverage, RescanOf: p.RescanOf, Version: "report/1", ID: p.ID, Query: p.Query, Digest: p.Digest, AsOf: first.AsOf, Checkpoint: p.Checkpoint + int64(n),
		Pages: n, Complete: n == len(p.Pages), Inventory: map[string]int{}, Conflicts: []string{}, Next: "resume or preview again"}
	r.Coverage = recovery.Coverage(p.Query.Window, first.From, first.AsOf, r.Complete && !first.VisibilityPending)
	seen := map[string]bool{}
	conflicts, webhooks := map[string]bool{}, map[string]bool{}
	for _, page := range p.Pages[:n] {
		for _, row := range page.webhooks(p.Query.Scope) {
			key := contract.Digest(row)
			if !webhooks[key] {
				r.Webhooks = append(r.Webhooks, row)
				webhooks[key] = true
			}
		}
		for _, d := range page.Actions {
			if !seen[d.ID] {
				seen[d.ID] = true
				r.Inventory[d.Inventory]++
			}
			switch d.Write {
			case "import":
				r.Imports++
			case "repeat":
				r.Repeats++
			}
			if (len(d.Conflicting) > 0 || d.Write == "conflict") && !conflicts[d.ID] {
				conflicts[d.ID] = true
				r.Conflicts = append(r.Conflicts, d.ID)
			}
		}
	}
	if r.Complete {
		r.Unconfirmed = p.Unconfirmed
		switch {
		case p.Connector == provider.StripeProfile && len(r.Conflicts) > 0:
			r.Next = "review conflicts, then export"
		case p.Connector == provider.StripeProfile:
			r.Next = "export and review unknown coverage"
		case r.Partial():
			r.Next = "review conflicts and rescan uncovered intervals"
		default:
			r.Next = "export"
		}
	}
	return r
}

type Observation struct {
	Version string `json:"schema_version"`
	provider.Refund
	ID            string           `json:"observation_id"`
	Channel       string           `json:"channel"`
	EventID       *string          `json:"provider_event_id"`
	Observed      contract.Instant `json:"observed_at"`
	Revision      string           `json:"revision"`
	Action        string           `json:"action"`
	RevisionState string           `json:"revision_state,omitempty"`
	Conflict      bool             `json:"conflict,omitempty"` // Set on export for every revision in this run's conflict set.
}

// The plan ID is the run ID, known to the caller even if the first response
// is lost. Only apply with an independent digest can create a run.
func (e Engine) start(ctx context.Context, p Plan, resume bool, hook func(string)) (int, string, error) {
	var cursor string
	var n int
	err := e.DB.Within(ctx, false, func(tx pgx.Tx) error {
		n, cursor = 0, ""
		var digest string
		var expired bool
		err := tx.QueryRow(ctx, "select digest,cursor_expired from alnico.runs where id=$1", p.ID).Scan(&digest, &expired)
		if errors.Is(err, pgx.ErrNoRows) && !resume {
			rev, err := store.Revision(ctx, tx, p.checkpointKey())
			if err != nil {
				return err
			}
			if rev != p.Checkpoint {
				return ErrStale
			}
			_, err = tx.Exec(ctx, "insert into alnico.runs(id,digest,plan) values($1,$2,$3)", p.ID, p.Digest, p)
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.Code == "23505" {
				return ErrStale
			}
			if err == nil && hook != nil {
				hook("created")
			}
			return err
		}
		if err != nil {
			return err
		}
		if digest != p.Digest {
			return ErrStale
		}
		n, cursor, err = progress(ctx, tx, p)
		if err == nil && expired {
			return provider.ErrCursor
		}
		return err
	})
	return n, cursor, err
}

func (e Engine) Apply(ctx context.Context, p Plan, approved, resume string) (Report, error) {
	return e.apply(ctx, p, approved, resume, nil)
}

func (e Engine) apply(ctx context.Context, p Plan, approved, resume string, hook func(string)) (Report, error) {
	if resume != "" {
		if resume != p.ID || approved != "" {
			return Report{}, ErrStale
		}
		approved = p.Digest // start also requires this exact previously approved digest in the store.
	}
	if err := e.Check(p, approved); err != nil {
		return Report{}, err
	}
	n, cursor, err := e.start(ctx, p, resume != "", hook)
	if errors.Is(err, provider.ErrCursor) {
		return p.expiredReport(n), err
	}
	if err != nil {
		if e.DB.Conn.IsClosed() {
			if resume == "" {
				return p.uncertain(n, ErrStartUncertain)
			}
			return p.uncertain(n, ErrUncertain)
		}
		return Report{}, err
	}
	inv := e.Inventory.Refunds()
	for n < len(p.Pages) {
		page, err := e.Read(ctx, p.Query, cursor)
		if errors.Is(err, provider.ErrSnapshot) {
			r := p.report(n)
			r.Next = err.Error()
			return r, err
		}
		if errors.Is(err, provider.ErrCursor) && cursor != "" {
			if markErr := e.expire(ctx, p.ID, n); markErr != nil {
				return p.report(n), markErr
			}
			return p.expiredReport(n), err
		}
		if err != nil {
			return p.report(n), err
		}
		if err = page.Validate(p.Query); err != nil {
			return p.report(n), err
		}
		want := p.Pages[n]
		if page.AsOf.Before(want.AsOf.Time) || !page.From.Equal(want.From.Time) || (page.Next == "") != (n == len(p.Pages)-1) {
			return p.staleReport(n), ErrStale
		}
		// Never expand reviewed coverage as the source clock advances.
		observed := page.Received
		if observed.IsZero() {
			observed = page.AsOf
		}
		page.AsOf, page.From = want.AsOf, want.From
		ids := make([]string, len(page.Records))
		for i, r := range page.Records {
			ids[i] = r.ID
		}
		err = e.DB.Within(ctx, false, func(tx pgx.Tx) error {
			var expired bool
			var stored int
			if err := tx.QueryRow(ctx, `select cursor_expired,(select count(*) from alnico.pages where run_id=$1)
 from alnico.runs where id=$1 for update`, p.ID).Scan(&expired, &stored); err != nil {
				return err
			}
			if expired {
				return provider.ErrCursor
			}
			// Another process applied this page under the same approval, such as
			// a killed command whose commit finished late. Nothing is stale.
			if stored != n {
				return store.ErrBusy
			}
			idx, err := store.Index(ctx, tx, ids)
			if err != nil {
				return err
			}
			got := summarize(p.Version, page, idx, inv)
			if contract.Digest(got) != contract.Digest(want) {
				return ErrStale
			}
			if hook != nil {
				hook("validated")
			}
			if err = store.Advance(ctx, tx, p.checkpointKey(), p.Checkpoint+int64(n)); err != nil {
				return err
			}
			var batch pgx.Batch
			for i, d := range got.Actions {
				if d.Write == "repeat" {
					continue
				}
				obs := Observation{Version: "observation/1", Refund: page.Records[i], ID: rand.Text(), Channel: "provider_api", Observed: observed, Revision: d.Revision, Action: d.Write}
				batch.Queue(`insert into alnico.observations(id,record_id,revision,action,payload)
 values($1,$2,$3,$4,$5)`, obs.ID, d.ID, d.Revision, d.Write, obs)
			}
			if batch.Len() > 0 {
				if err = tx.SendBatch(ctx, &batch).Close(); err != nil {
					return err
				}
			}
			_, err = tx.Exec(ctx, "insert into alnico.pages(run_id,ordinal,cursor,result) values($1,$2,$3,$4)", p.ID, n+1, page.Next, got)
			if err == nil && hook != nil {
				hook("before")
			}
			return err
		})
		if err != nil {
			if e.DB.Conn.IsClosed() {
				return p.uncertain(n, ErrUncertain)
			}
			if errors.Is(err, provider.ErrCursor) {
				return p.expiredReport(n), err
			}
			// A concurrent write can invalidate the reviewed effects even
			// when it advances a different window's checkpoint.
			var pg *pgconn.PgError
			if errors.Is(err, store.ErrStale) || (errors.As(err, &pg) && pg.Code == "23505") {
				err = ErrStale
			}
			if errors.Is(err, ErrStale) {
				return p.staleReport(n), err
			}
			if errors.Is(err, store.ErrBusy) {
				r := p.report(n)
				r.Next = err.Error()
				return r, err
			}
			return p.report(n), err
		}
		if hook != nil {
			hook("after")
		}
		n++
		cursor = page.Next
	}
	return p.report(n), nil
}
