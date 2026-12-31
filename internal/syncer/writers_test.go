package syncer

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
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
	waitFor(ctx, t, observer, "select cardinality(pg_blocking_pids($1)) > 0", b)
	close(release)
	success := false
	for range 2 {
		if err := <-done; err == nil {
			success = true
		} else if !errors.Is(err, store.ErrBusy) { // The same approval still holds.
			t.Error(err)
		}
	}
	out, err := a.Export(ctx, p.ID)
	if !success || err != nil || out.Report.Imports != 1 || len(out.Observations) != 1 || out.Report.Checkpoint != 15 {
		t.Fatal(out, err)
	}
}

// Independent tenants keep committing pages while readers preview and export.
// A repeated command can start while the server still commits the page of a
// killed one. The run moved on, but its approval has not changed.
func TestRepeatedApprovalStaysValid(t *testing.T) {
	a, q, src := setup(t)
	ctx := t.Context()
	p, err := a.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	b := newClient(t, a)
	b.Read = func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
		if _, err := a.Apply(ctx, p, p.Digest, ""); err != nil {
			t.Error(err)
		}
		return src.Read(ctx, q, cursor)
	}
	r, err := b.Apply(ctx, p, p.Digest, "")
	if !errors.Is(err, store.ErrBusy) || r.ID != p.ID || r.Imports != 0 || !strings.Contains(r.Next, "repeat") {
		t.Fatal(r, err)
	}
	r, err = b.Apply(ctx, p, p.Digest, "")
	if err != nil || !r.Complete || r.Imports != 1 || r.Checkpoint != 15 {
		t.Fatal(r, err)
	}
}

func TestSustainedWritersAndReaders(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	const tenants, scans, pages, size = 6, 3, 5, 20
	var wg sync.WaitGroup
	for range tenants {
		e, q, src := setup(t)
		src.Limit = size
		base := src.Records[0]
		reader := newClient(t, e)
		// The reader owns its source, so only the database is shared.
		view := *src
		view.Records = numbered(base, (pages+scans)*size)
		reader.Read = view.Read
		started := make(chan string, scans)
		done := make(chan struct{})
		wg.Go(func() {
			defer close(done)
			defer close(started)
			for n := range scans {
				// Each scan adds one page of new refunds to the overlap.
				src.Records = numbered(base, (pages+n)*size)
				p, err := e.Preview(ctx, q)
				if err != nil {
					t.Error("writer preview", err)
					return
				}
				announced := false
				r, err := e.apply(ctx, p, p.Digest, "", func(at string) {
					if at == "after" && !announced {
						announced = true
						started <- p.ID
					}
				})
				want := size
				if n == 0 {
					want = pages * size
				}
				if err != nil || !r.Complete || r.Imports != want || r.Pages != pages+n {
					t.Error("writer", r.Pages, r.Imports, r.Next, err)
					return
				}
				out, err := e.Export(ctx, p.ID)
				if err != nil || !reflect.DeepEqual(out.Report, r) || len(out.Observations) != len(src.Records) {
					t.Error("final export", len(out.Observations), err)
					return
				}
			}
		})
		wg.Go(func() {
			for id := range started {
				for active := true; active; {
					select {
					case <-done:
						active = false
					default:
						active = len(started) == 0
					}
					if _, err := reader.Preview(ctx, q); err != nil {
						t.Error("reader preview", err)
						return
					}
					out, err := reader.Export(ctx, id)
					if err != nil || out.Report.Pages < 1 || len(out.Observations) != out.Report.Pages*size {
						t.Error("inconsistent export", out.Report.Pages, len(out.Observations), err)
						return
					}
				}
			}
		})
	}
	wg.Wait()
}

// Readers must wait out an open write rather than abort it or see half a page.
func TestReadersWaitForSafeSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	e, q, src := setup(t)
	src.Limit = 2
	src.Records = numbered(src.Records[0], 6)
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	exporter, previewer, observer := newClient(t, e), newClient(t, e), newClient(t, e)
	ready, release := make(chan struct{}), make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	defer open()
	written := make(chan error, 1)
	go func() {
		validated := 0
		r, err := e.apply(ctx, p, p.Digest, "", func(at string) {
			if at != "validated" {
				return
			}
			if validated++; validated == 2 {
				close(ready)
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
		})
		if err == nil && (!r.Complete || r.Imports != 6) {
			err = fmt.Errorf("incomplete write: %d", r.Imports)
		}
		written <- err
	}()
	select {
	case <-ready:
	case err := <-written:
		t.Fatal("writer stopped", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	read := make(chan error, 2)
	go func() {
		out, err := exporter.Export(ctx, p.ID)
		if err == nil && (out.Report.Pages < 1 || len(out.Observations) != out.Report.Pages*2) {
			err = fmt.Errorf("inconsistent export: %d pages, %d observations", out.Report.Pages, len(out.Observations))
		}
		read <- err
	}()
	go func() {
		next, err := previewer.Preview(ctx, q)
		repeats := 0
		if err == nil {
			for _, page := range next.Pages {
				for _, d := range page.Actions {
					if d.Write == "repeat" {
						repeats++
					}
				}
			}
			if int64(repeats) != (next.Checkpoint-14)*2 {
				err = fmt.Errorf("inconsistent preview: checkpoint %d, %d repeats", next.Checkpoint, repeats)
			}
		}
		read <- err
	}()
	for _, client := range []Engine{exporter, previewer} {
		waitFor(ctx, t, observer, "select cardinality(pg_safe_snapshot_blocking_pids($1)) > 0", client)
	}
	open()
	for _, done := range []chan error{written, read, read} {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func waitFor(ctx context.Context, t *testing.T, observer Engine, query string, client Engine) {
	t.Helper()
	pid := client.DB.Conn.PgConn().PID()
	for {
		var waiting bool
		if err := observer.DB.Conn.QueryRow(ctx, query, pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

type batchTrace struct {
	inserted int
	failed   []string
}

func (b *batchTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (b *batchTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (b *batchTrace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return ctx
}
func (b *batchTrace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}
func (b *batchTrace) TraceBatchQuery(_ context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	var pg *pgconn.PgError
	if errors.As(data.Err, &pg) {
		b.failed = append(b.failed, pg.Code)
	} else if data.Err == nil {
		b.inserted += int(data.CommandTag.RowsAffected())
	}
}

func TestLateUniqueConflictRollsBack(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	e, q, src := setup(t)
	const records = 5
	src.Records = numbered(src.Records[0], records)
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	trace := &batchTrace{}
	config := e.DB.Conn.Config()
	config.Tracer = trace
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	client := e
	client.DB.Conn = conn

	// A read-committed peer stays outside serializable conflict tracking.
	// PostgreSQL then reports the duplicate key itself instead of 40001.
	peer, observer := newClient(t, e), newClient(t, e)
	tx, err := peer.DB.Conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	last := p.Pages[0].Actions[records-1]
	obs := Observation{Version: "observation/1", Refund: src.Records[records-1], ID: rand.Text(), Channel: "provider_api", Observed: p.Pages[0].AsOf, Revision: last.Revision, Action: last.Write}
	if _, err = tx.Exec(ctx, "select set_config('alnico.scope', $1::jsonb::text, true)", q.Scope); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "insert into alnico.observations(id,record_id,revision,action,payload) values($1,$2,$3,$4,$5)", obs.ID, last.ID, last.Revision, last.Write, obs); err != nil {
		t.Fatal(err)
	}
	type result struct {
		report Report
		err    error
	}
	done := make(chan result, 1)
	go func() {
		r, err := client.Apply(ctx, p, p.Digest, "")
		done <- result{r, err}
	}()
	// The batch has passed validation and now waits on the uncommitted key.
	waitFor(ctx, t, observer, "select cardinality(pg_blocking_pids($1)) > 0", client)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	loser := <-done
	if !errors.Is(loser.err, ErrStale) || loser.report.Pages != 0 || loser.report.Imports != 0 || loser.report.Checkpoint != 14 {
		t.Fatal(loser)
	}
	if trace.inserted != records-1 || !reflect.DeepEqual(trace.failed, []string{"23505"}) {
		t.Fatal("expected a late duplicate key", trace)
	}
	if err = e.DB.Within(ctx, true, func(tx pgx.Tx) error {
		var pages, observations, revision int
		var id string
		err := tx.QueryRow(ctx, `select (select count(*) from alnico.pages),(select count(*) from alnico.observations),
			(select max(id) from alnico.observations),revision from alnico.checkpoints`).Scan(&pages, &observations, &id, &revision)
		if err == nil && (pages != 0 || observations != 1 || id != obs.ID || revision != 14) {
			t.Fatal(pages, observations, id, revision)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, out := scan(ctx, t, e, q)
	if out.Report.Imports != records-1 || out.Report.Repeats != 1 || len(out.Observations) != records {
		t.Fatal(out)
	}
}
