package syncer

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/store"
)

var ErrUncertain = errors.New("commit outcome unknown: reconnect and resume with the original plan to verify progress")
var ErrStartUncertain = errors.New("run creation uncertain: reconnect and repeat --apply with the original plan and approval digest")

func (p Plan) uncertain(n int, err error) (Report, error) {
	r := p.report(n)
	r.CommitUnknown = true
	r.Next = err.Error()
	return r, err
}

// Reconstruct only a contiguous, verified prefix. Each committed result
// must equal its approved actions and bind the stored continuation. Reports
// can then count those actions without trusting a client-side page counter.
func progress(ctx context.Context, tx pgx.Tx, p Plan) (int, string, error) {
	rows, err := tx.Query(ctx, "select ordinal,cursor,result from alnico.pages where run_id=$1 order by ordinal", p.ID)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	n := 0
	var cursor string
	for rows.Next() {
		var ordinal int
		var result Summary
		if err := rows.Scan(&ordinal, &cursor, &result); err != nil {
			return 0, "", err
		}
		if ordinal != n+1 || n >= len(p.Pages) || contract.Digest(result) != contract.Digest(p.Pages[n]) || result.digest(cursor) != result.Digest || (cursor == "") != (ordinal == len(p.Pages)) {
			return 0, "", errors.New("invalid committed page: stop and check run evidence")
		}
		n++
	}
	return n, cursor, rows.Err()
}

func (p Plan) staleReport(n int) Report {
	r := p.report(n)
	r.Next = "check committed pages and preview again"
	return r
}

func (p Plan) expiredReport(n int) Report {
	r := p.report(n)
	r.Next = "preview with --rescan-of " + p.ID + " and a bounded request covering the expired window"
	return r
}

func (e Engine) expire(ctx context.Context, id string, n int) error {
	return e.DB.Within(ctx, false, func(tx pgx.Tx) error {
		// Never retire a run if another client has already advanced it.
		tag, err := tx.Exec(ctx, `update alnico.runs set cursor_expired=true where id=$1
        and (select count(*) from alnico.pages where run_id=$1)=$2`, id, n)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return store.ErrBusy
		}
		return nil
	})
}
