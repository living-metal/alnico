// Package store binds each transaction to the operator's configured scope.
package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/recovery"
)

type DB struct {
	Conn  *pgx.Conn
	Scope contract.Scope
}

func (d DB) Within(ctx context.Context, readOnly bool, fn func(pgx.Tx) error) error {
	if err := d.Scope.Validate(); err != nil {
		return err
	}
	opts := pgx.TxOptions{IsoLevel: pgx.Serializable}
	if readOnly {
		opts.AccessMode = pgx.ReadOnly
	}
	return pgx.BeginTxFunc(ctx, d.Conn, opts, func(tx pgx.Tx) error {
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
	})
}

func Index(ctx context.Context, tx pgx.Tx) (recovery.Index, error) {
	rows, err := tx.Query(ctx, "select record_id,revision,action,coalesce((payload->>'provider_revision')::bigint,0) from alnico.observations")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	idx := recovery.Index{}
	for rows.Next() {
		var id, rev, action string
		var order int64
		if err := rows.Scan(&id, &rev, &action, &order); err != nil {
			return nil, err
		}
		if idx[id] == nil {
			idx[id] = map[string]recovery.Version{}
		}
		idx[id][rev] = recovery.Version{Order: order, Conflict: action == "conflict"}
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
