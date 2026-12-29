package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/recovery"
)

type Evidence struct {
	Report       Report
	Observations []Observation
}
type Manifest struct {
	Version   string              `json:"schema_version"`
	Connector string              `json:"connector"`
	Query     contract.Request    `json:"query"`
	ID        string              `json:"run_id"`
	Partial   bool                `json:"partial"`
	Coverage  []recovery.Interval `json:"coverage"`
	Files     map[string]string   `json:"sha256"`
}

// Export follows the exact revisions referenced by this run's committed pages.
// Later overlapping scans cannot change the evidence of an earlier run.
func (e Engine) Export(ctx context.Context, id string) (Evidence, error) {
	out := Evidence{Observations: []Observation{}}
	err := e.DB.Within(ctx, true, func(tx pgx.Tx) error {
		var p Plan
		var expired bool
		if err := tx.QueryRow(ctx, "select plan,cursor_expired from alnico.runs where id=$1", id).Scan(&p, &expired); err != nil {
			return err
		}
		if p.Query.Scope != e.DB.Scope || p.Digest != p.digest() || p.ID != id || len(p.Pages) == 0 {
			return errors.New("invalid run evidence")
		}
		count, _, err := progress(ctx, tx, p)
		if err != nil {
			return err
		}
		if expired {
			out.Report = p.expiredReport(count)
		} else {
			out.Report = p.report(count)
		}
		// Resolve the exact revisions once, including conflicts. The materialized
		// set keeps PostgreSQL from scanning account history for every page.
		rows, err := tx.Query(ctx, `with wanted as materialized (
			select distinct p.scope, d->>'record_id' as record_id, r.revision
			from alnico.pages p
			cross join lateral jsonb_array_elements(p.result->'actions') d
			cross join lateral jsonb_array_elements_text(
				jsonb_build_array(d->>'revision') || coalesce(d->'conflicting_revisions','[]'::jsonb)
			) r(revision)
			where p.run_id=$1
		)
		select o.payload from wanted w
		left join alnico.observations o using (scope, record_id, revision)
		order by w.record_id, w.revision`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o Observation
			if err := rows.Scan(&o); err != nil {
				return err
			}
			if o.Scope != e.DB.Scope || (o.RevisionKey() != o.Revision && contract.Digest(o.Refund) != o.Revision) {
				return errors.New("invalid stored observation")
			}
			out.Observations = append(out.Observations, o)
		}
		return rows.Err()
	})
	return out, err
}

// Write creates a private directory and writes the manifest last. Without a
// manifest, consumers must treat a directory as an unfinished export.
func (e Evidence) Write(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	r := e.Report
	m := Manifest{Version: "evidence/1", Connector: profile, Query: r.Query, ID: r.ID, Partial: r.Partial(), Coverage: r.Coverage, Files: map[string]string{}}
	for name, v := range map[string]any{"report.json": r, "observations.json": e.Observations} {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		b = append(b, '\n')
		if err = root.WriteFile(name, b, 0600); err != nil {
			return err
		}
		m.Files[name] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return root.WriteFile("manifest.json", append(b, '\n'), 0600)
}
