package syncer

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
)

func TestCompetingWriters(t *testing.T) {
	for _, name := range []string{"same checkpoint", "overlapping windows"} {
		t.Run(name, func(t *testing.T) {
			a, q, _ := setup(t)
			b := newClient(t, a)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			left, err := a.Preview(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			if name == "overlapping windows" {
				q.Start.Time = q.Start.Add(-time.Hour)
			}
			right, err := b.Preview(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			// Hold the second serializable transaction after it has validated
			// the original snapshot. Commit the winner before releasing it.
			ready, release := make(chan struct{}), make(chan struct{})
			type result struct {
				report Report
				err    error
			}
			done := make(chan result, 1)
			go func() {
				waited := false
				r, err := b.apply(ctx, right, right.Digest, "", func(point string) {
					if point == "validated" && !waited {
						waited = true
						close(ready)
						select {
						case <-release:
						case <-ctx.Done():
						}
					}
				})
				done <- result{r, err}
			}()
			select {
			case <-ready:
			case res := <-done:
				t.Fatal("second writer stopped early", res)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			winner, err := a.Apply(ctx, left, left.Digest, "")
			close(release)
			loser := <-done
			if err != nil || winner.Checkpoint != 15 || winner.Imports != 1 || !errors.Is(loser.err, ErrStale) || loser.report.Pages != 0 || loser.report.Imports != 0 {
				t.Fatal(winner, err, loser)
			}
			out, err := b.Export(ctx, right.ID)
			if err != nil || len(out.Observations) != 0 || out.Report.Pages != 0 || out.Report.Coverage[0].Status != "unknown" {
				t.Fatal(out, err)
			}
			if err = b.DB.Within(ctx, true, func(tx pgx.Tx) error {
				var pages, obs, checkpoints, rev int
				err := tx.QueryRow(ctx, `select (select count(*) from alnico.pages),(select count(*) from alnico.observations),count(*),sum(revision) from alnico.checkpoints`).Scan(&pages, &obs, &checkpoints, &rev)
				if err == nil && (pages != 1 || obs != 1 || checkpoints != 1 || rev != 15) {
					t.Fatal(pages, obs, checkpoints, rev)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			_, retry := scan(ctx, t, b, q)
			if retry.Report.Imports != 0 || retry.Report.Repeats != 1 || len(retry.Observations) != 1 {
				t.Fatal(retry)
			}
		})
	}
}

func TestScopeDimensions(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	first, out := scan(ctx, t, e, q)
	peer := newClient(t, e)
	peer.Inventory = nil
	for _, field := range []string{"tenant", "environment", "provider", "account"} {
		t.Run(field, func(t *testing.T) {
			other := q
			dim := map[string]*string{"tenant": &other.Scope.Tenant, "environment": &other.Scope.Environment, "provider": &other.Scope.Provider, "account": &other.Scope.Account}[field]
			*dim = ""
			peer.DB.Scope = other.Scope
			if _, err := peer.Export(ctx, first.ID); err == nil {
				t.Fatal("missing scope accepted")
			}
			*dim = "other-" + q.Scope.Tenant
			peer.DB.Scope = other.Scope
			if _, err := peer.Export(ctx, first.ID); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal("cross-scope export", err)
			}
			if _, err := peer.Apply(ctx, first, first.Digest, ""); !errors.Is(err, ErrStale) {
				t.Fatal("cross-scope apply", err)
			}
			err := peer.DB.Within(ctx, false, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, "insert into alnico.checkpoints(scope,query_key,revision) values($1,'foreign',0)", q.Scope)
				return err
			})
			var pg *pgconn.PgError
			if !errors.As(err, &pg) || pg.Code != "42501" {
				t.Fatal("cross-scope insert", err)
			}
			// A fixture reader lets us independently vary provider and mode
			// without widening the supported synthetic connector profile.
			peer.Read = func(readCtx context.Context, _ contract.Request, cursor string) (provider.Page, error) {
				page, err := src.Read(readCtx, q, cursor)
				if err == nil {
					page.Records[0].Scope = other.Scope
				}
				return page, err
			}
			p, isolated := scan(ctx, t, peer, other)
			if p.Checkpoint != 0 || isolated.Report.Imports != 1 || len(isolated.Observations) != 1 || isolated.Observations[0].Scope != other.Scope || isolated.Observations[0].ID == out.Observations[0].ID {
				t.Fatal(isolated)
			}
			if _, err = e.Export(ctx, p.ID); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatal(err)
			}
			if err = e.DB.Within(ctx, true, func(tx pgx.Tx) error {
				rev, err := store.Revision(ctx, tx, queryKey(q))
				if rev != 15 {
					t.Fatal(rev)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIndependentWriters(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const clients = 12
	start := make(chan struct{})
	done := make(chan error, clients)
	for range clients {
		e, q, _ := setup(t)
		p, err := e.Preview(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			select {
			case <-ctx.Done():
				done <- ctx.Err()
				return
			case <-start:
			}
			r, err := e.Apply(ctx, p, p.Digest, "")
			if err == nil && (!r.Complete || r.Imports != 1 || r.Checkpoint != 15 || r.Query.Scope != q.Scope) {
				err = errors.New("incorrect isolated import")
			}
			done <- err
		}()
	}
	close(start)
	for range clients {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestRetryRollbackAndPageFilter(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	extra := src.Records[0]
	extra.ID = "other"
	src.Records = append(src.Records, extra)
	scan(ctx, t, e, q)
	attempts := 0
	err := e.DB.Within(ctx, false, func(tx pgx.Tx) error {
		attempts++
		if err := store.Advance(ctx, tx, queryKey(q), 15); err != nil {
			return err
		}
		if attempts == 1 {
			_, err := tx.Exec(ctx, `do $$ begin raise exception 'retry' using errcode = '40001'; end $$`)
			return err
		}
		idx, err := store.Index(ctx, tx, []string{"rf_018"})
		if err == nil && (len(idx) != 1 || len(idx["rf_018"]) != 1) {
			t.Fatal(idx)
		}
		return err
	})
	if err != nil || attempts != 2 {
		t.Fatal(attempts, err)
	}
}

func TestConcurrentStart(t *testing.T) {
	a, q, _ := setup(t)
	b := newClient(t, a)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p, err := a.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the first insert uncommitted while the second client starts.
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 2)
	go func() {
		_, err := a.apply(ctx, p, p.Digest, "", func(point string) {
			if point == "created" {
				select {
				case ready <- struct{}{}:
				case <-ctx.Done():
				}
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
		})
		done <- err
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal("first writer stopped", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() {
		_, err := b.Apply(ctx, p, p.Digest, "")
		done <- err
	}()
	observer := newClient(t, a)
	for {
		var waiting bool
		if err := observer.DB.Conn.QueryRow(ctx, "select cardinality(pg_blocking_pids($1)) > 0", b.DB.Conn.PgConn().PID()).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	success := false
	for range 2 {
		if err := <-done; err == nil {
			success = true
		} else if !errors.Is(err, ErrStale) {
			t.Error(err)
		}
	}
	out, err := a.Export(ctx, p.ID)
	if !success || err != nil || out.Report.Imports != 1 || len(out.Observations) != 1 || out.Report.Checkpoint != 15 {
		t.Fatal(out, err)
	}
}
