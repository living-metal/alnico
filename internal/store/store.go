// Package store binds each transaction to the operator's configured scope.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/recovery"
)

type DB struct {
	Conn  *pgx.Conn
	Scope contract.Scope
}

// Serializable reads lock whole index pages, so unrelated tenants can abort
// each other. Allow many short retries before giving up.
const maxRetries = 40

var ErrBusy = errors.New("database busy or run in use: repeat this command")

// Within retries only writes that PostgreSQL explicitly rolled back. The
// callback may run again and must keep all effects inside the transaction.
func (d DB) Within(ctx context.Context, readOnly bool, fn func(pgx.Tx) error) error {
	if err := d.Scope.Validate(); err != nil {
		return err
	}
	opts := pgx.TxOptions{IsoLevel: pgx.Serializable}
	if readOnly {
		opts.AccessMode = pgx.ReadOnly
		opts.DeferrableMode = pgx.Deferrable
	}
	run := func(tx pgx.Tx) error {
		b, err := json.Marshal(d.Scope)
		if err != nil {
			return err
		}
		// Administrators and BYPASSRLS roles would otherwise read every account.
		var isolated bool
		err = tx.QueryRow(ctx, `select
			pg_catalog.row_security_active('alnico.observations') and
			pg_catalog.row_security_active('alnico.checkpoints') and
			pg_catalog.row_security_active('alnico.runs') and
			pg_catalog.row_security_active('alnico.pages'),
			pg_catalog.set_config('alnico.scope', $1, true)`, string(b)).Scan(&isolated, nil)
		if err != nil {
			return err
		}
		if !isolated {
			return errors.New("row security inactive: connect as alnico_app")
		}
		return fn(tx)
	}
	for attempt := 0; ; attempt++ {
		err := pgx.BeginTxFunc(ctx, d.Conn, opts, run)
		var pg *pgconn.PgError
		if readOnly || !errors.As(err, &pg) || (pg.Code != "40001" && pg.Code != "40P01") {
			return err
		}
		if attempt == maxRetries {
			return ErrBusy
		}
		// Random waits keep competing writers from colliding in step again.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(rand.N(time.Millisecond << min(attempt, 8))): // #nosec G404 -- backoff jitter
		}
	}
}

// Index loads only records referenced by this scan or page.
func Index(ctx context.Context, tx pgx.Tx, ids []string) (recovery.Index, error) {
	const query = `select record_id,revision,action,coalesce((payload->>'provider_revision')::bigint,0),
    case when right(payload->>'occurred_at',1) <> 'Z' then payload end
    from alnico.observations where record_id = any($1)`
	rows, err := tx.Query(ctx, query, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	idx := recovery.Index{}
	for rows.Next() {
		var id, rev, action string
		var order int64
		var offset *provider.Refund
		if err := rows.Scan(&id, &rev, &action, &order, &offset); err != nil {
			return nil, err
		}
		if idx[id] == nil {
			idx[id] = map[string]recovery.Version{}
		}
		// Pre-UTC fingerprints may differ for the same instant. Keep the
		// original key for joins against immutable page and observation rows.
		key := rev
		if offset != nil {
			key = offset.RevisionKey()
		}
		if prior, ok := idx[id][key]; ok {
			// Prefer the original import to a later offset-only conflict.
			if !prior.Conflict || (action == "conflict" && prior.Stored <= rev) {
				continue
			}
		}
		idx[id][key] = recovery.Version{Order: order, Conflict: action == "conflict", Stored: rev}
	}
	return idx, rows.Err()
}

var ErrStale = errors.New("checkpoint changed")

func Revision(ctx context.Context, tx pgx.Tx, key string) (int64, error) {
	var rev int64
	err := tx.QueryRow(ctx, "select revision from alnico.checkpoints where query_key=$1", key).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return rev, err
}

func Advance(ctx context.Context, tx pgx.Tx, key string, previous int64) error {
	if previous == 0 {
		if _, err := tx.Exec(ctx, "insert into alnico.checkpoints(query_key,revision) values($1,0) on conflict do nothing", key); err != nil {
			return err
		}
	}
	result, err := tx.Exec(ctx, "update alnico.checkpoints set revision=revision+1 where query_key=$1 and revision=$2", key, previous)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrStale
	}
	return nil
}
