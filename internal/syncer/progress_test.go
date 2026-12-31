package syncer

import (
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
)

// Intercept the first message of the COMMIT reply after TLS decoding.
// Let PostgreSQL errors through so a serialization failure can retry.
type interruptedReader struct {
	io.Reader
	loseReply atomic.Bool
}

func (r *interruptedReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if n > 0 && r.loseReply.Swap(false) && b[0] == 'C' { // CommandComplete
		return 0, net.ErrClosed
	}
	return n, err
}

func TestUnknownCommit(t *testing.T) {
	// Exit 5 tells operators to repeat the interrupted command, so repeating
	// either one must recover the run.
	for _, name := range []string{"before/resume", "before/apply", "lost reply/resume", "lost reply/apply"} {
		t.Run(name, func(t *testing.T) {
			point, retry, _ := strings.Cut(name, "/")
			ctx := t.Context()
			e, q, src := setup(t)
			src.Limit = 1
			second := src.Records[0]
			second.ID = "second"
			src.Records = append(src.Records, second, second)
			p, err := e.Preview(ctx, q)
			if err != nil {
				t.Fatal(err)
			}

			client, wire := faultClient(t, e)
			commits := 0
			partial, err := client.apply(ctx, p, p.Digest, "", func(at string) {
				if at == "after" {
					commits++
				}
				if at == "before" && commits == 1 {
					if point == "before" {
						_ = client.DB.Conn.PgConn().Conn().Close()
					} else {
						wire.loseReply.Store(true)
					}
				}
			})
			if !errors.Is(err, ErrUncertain) || !partial.CommitUnknown || partial.Checkpoint != 15 || partial.Pages != 1 {
				t.Fatal(partial, err)
			}
			want := 1
			if point == "lost reply" {
				want = 2
			}
			durable, err := e.Export(ctx, p.ID)
			if err != nil || durable.Report.Pages != want || durable.Report.Imports != want || len(durable.Observations) != want {
				t.Fatal(durable, err)
			}
			calls := 0
			e.Read = func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
				calls++
				return src.Read(ctx, q, cursor)
			}
			approved, id := "", p.ID
			if retry == "apply" {
				approved, id = p.Digest, ""
			}
			resumed, err := e.Apply(ctx, p, approved, id)
			if err != nil || !resumed.Complete || calls != 3-want || resumed.Imports != 2 || resumed.Repeats != 1 || resumed.Checkpoint != 17 {
				t.Fatal(resumed, calls, err)
			}
			again, err := e.Apply(ctx, p, "", p.ID)
			if err != nil || !reflect.DeepEqual(again, resumed) || calls != 3-want {
				t.Fatal(again, err)
			}
			final, err := e.Export(ctx, p.ID)
			if err != nil || !reflect.DeepEqual(final.Report, resumed) {
				t.Fatal(final, err)
			}

			// Same corpus in an independent scope. Normalize only generated
			// identities, the isolated tenant and the scope-bound digests.
			clean, cq, cs := setup(t)
			cs.Limit = 1
			other := cs.Records[0]
			other.ID = second.ID
			cs.Records = append(cs.Records, other, other)
			_, baseline := scan(ctx, t, clean, cq)
			baseline.Report.ID = final.Report.ID
			baseline.Report.Digest = final.Report.Digest
			baseline.Report.Query.Scope = q.Scope
			if len(baseline.Observations) != len(final.Observations) {
				t.Fatal(final)
			}
			for i := range baseline.Observations {
				o := &baseline.Observations[i]
				o.Scope = q.Scope
				o.ID = final.Observations[i].ID
				o.Revision = o.RevisionKey()
			}
			if !reflect.DeepEqual(final, baseline) {
				t.Fatal(final, baseline)
			}
		})
	}
}

func TestExpiredCursorRequiresNewPreview(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	src.Limit = 1
	second := src.Records[0]
	second.ID = "second"
	src.Records = append(src.Records, second)
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	counted := func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
		reads++
		return src.Read(ctx, q, cursor)
	}
	e.Read = counted
	if _, err = e.PreviewRescan(ctx, q, p.ID); err == nil || reads != 0 {
		t.Fatal("accepted unknown run", reads)
	}
	if _, _, err = e.start(ctx, p, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = e.PreviewRescan(ctx, q, p.ID); err == nil || reads != 0 {
		t.Fatal("accepted open run", reads)
	}
	e.Read = func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
		if cursor != "" {
			return provider.Page{}, provider.ErrCursor
		}
		return src.Read(ctx, q, cursor)
	}
	expired, err := e.Apply(ctx, p, p.Digest, "")
	if !errors.Is(err, provider.ErrCursor) || expired.Checkpoint != 15 || expired.Complete || !strings.Contains(expired.Next, "--rescan-of") {
		t.Fatal(expired, err)
	}
	e = newClient(t, e)
	e.Read = counted
	if r, err := e.Apply(ctx, p, "", p.ID); !errors.Is(err, provider.ErrCursor) || !reflect.DeepEqual(r, expired) {
		t.Fatal(r, err)
	}
	narrow := q
	narrow.End.Time = narrow.End.Add(-time.Hour)
	if _, err = e.PreviewRescan(ctx, narrow, p.ID); err == nil {
		t.Fatal("accepted truncated end")
	}
	narrow = q
	narrow.Start.Time = narrow.Start.Add(time.Hour)
	if _, err = e.PreviewRescan(ctx, narrow, p.ID); err == nil {
		t.Fatal("accepted omitted gap")
	}
	foreign := newClient(t, e)
	foreign.Inventory = nil
	foreign.DB.Scope.Account = "other"
	other := q
	other.Scope = foreign.DB.Scope
	if _, err = foreign.PreviewRescan(ctx, other, p.ID); err == nil {
		t.Fatal("accepted run from another scope")
	}
	if reads != 0 {
		t.Fatal("rejected rescan read the provider", reads)
	}
	wider := q
	wider.Start.Time = wider.Start.Add(-time.Hour)
	next, err := e.PreviewRescan(ctx, wider, p.ID)
	if err != nil || next.ID == p.ID || next.RescanOf != p.ID || next.Checkpoint != 0 {
		t.Fatal(next, err)
	}
	r, err := e.Apply(ctx, next, next.Digest, "")
	if err != nil || !r.Complete || r.Imports != 1 || r.Repeats != 1 || r.Coverage[len(r.Coverage)-1].Status != "unknown" {
		t.Fatal(r, err)
	}
	if err = e.expire(ctx, next.ID, r.Pages-1); !errors.Is(err, store.ErrBusy) {
		t.Fatal("expired a run that advanced", err)
	}
	if _, err = e.Apply(ctx, next, "", next.ID); err != nil {
		t.Fatal(err)
	}
	old, err := e.Export(ctx, p.ID)
	if err != nil || !reflect.DeepEqual(old.Report, expired) || len(old.Observations) != 1 || old.Report.Coverage[0].Status != "unknown" {
		t.Fatal(old, err)
	}
}

func TestRejectInconsistentProgress(t *testing.T) {
	e, q, _ := setup(t)
	ctx := t.Context()
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.start(ctx, p, false, nil); err != nil {
		t.Fatal(err)
	}
	// Simulate a damaged committed record. It cannot certify a page just
	// because the ordinal exists.
	broken := p.Pages[0]
	broken.Actions = nil
	if err = e.DB.Within(ctx, false, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "insert into alnico.pages(run_id,ordinal,cursor,result) values($1,1,'',$2)", p.ID, broken)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(ctx, p, "", p.ID); err == nil {
		t.Fatal("resumed damaged progress")
	}
	if _, err = e.Export(ctx, p.ID); err == nil {
		t.Fatal("exported damaged progress")
	}
}

func faultClient(t *testing.T, e Engine) (Engine, *interruptedReader) {
	t.Helper()
	config := e.DB.Conn.Config()
	var wire *interruptedReader
	config.BuildFrontend = func(r io.Reader, w io.Writer) *pgproto3.Frontend {
		wire = &interruptedReader{Reader: r}
		return pgproto3.NewFrontend(wire, w)
	}
	client := e
	conn, err := pgx.ConnectConfig(t.Context(), config)
	client.DB.Conn = conn
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })

	return client, wire
}

func TestUnknownRunCreation(t *testing.T) {
	for _, point := range []string{"before", "lost reply"} {
		t.Run(point, func(t *testing.T) {
			ctx := t.Context()
			e, q, _ := setup(t)
			p, err := e.Preview(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			client, wire := faultClient(t, e)
			r, err := client.apply(ctx, p, p.Digest, "", func(at string) {
				if at == "created" {
					if point == "before" {
						_ = client.DB.Conn.PgConn().Conn().Close()
					} else {
						wire.loseReply.Store(true)
					}
				}
			})
			if !errors.Is(err, ErrStartUncertain) || !r.CommitUnknown || r.ID != p.ID || !strings.Contains(r.Next, "--apply") || r.Pages != 0 || r.Checkpoint != 14 {
				t.Fatal(r, err)
			}
			_, err = e.Export(ctx, p.ID)
			if (point == "before" && !errors.Is(err, pgx.ErrNoRows)) || (point == "lost reply" && err != nil) {
				t.Fatal(point, err)
			}
			for range 2 {
				r, err = e.Apply(ctx, p, p.Digest, "")
				if err != nil || r.ID != p.ID || r.Checkpoint != 15 || r.Imports != 1 || r.CommitUnknown {
					t.Fatal(r, err)
				}
			}
		})
	}
}

func TestShortSnapshotDoesNotExpireRun(t *testing.T) {
	e, q, src := setup(t)
	ctx := t.Context()
	src.Limit = 1
	second := src.Records[0]
	second.ID = "rf_second"
	src.Records = append(src.Records, second)
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	// Pause on the second page, then reconnect with a shorter snapshot.
	e.Read = func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
		if cursor != "" {
			return provider.Page{}, context.Canceled
		}
		return src.Read(ctx, q, cursor)
	}
	if r, err := e.Apply(ctx, p, p.Digest, ""); !errors.Is(err, context.Canceled) || r.Pages != 1 {
		t.Fatal(r, err)
	}
	e = newClient(t, e)
	short := *src
	short.Records = short.Records[:1]
	e.Read = short.Read
	r, err := e.Apply(ctx, p, "", p.ID)
	if !errors.Is(err, provider.ErrSnapshot) || !strings.Contains(r.Next, "--provider-dir") || r.Pages != 1 {
		t.Fatal(r, err)
	}
	e.Read = src.Read
	r, err = e.Apply(ctx, p, "", p.ID)
	if err != nil || !r.Complete || r.Imports != 2 || r.Checkpoint != 16 {
		t.Fatal(r, err)
	}
}
