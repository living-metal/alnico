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
	IncludeBeryl bool
	Payouts      *PayoutEvidence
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

// Use only the verified page prefix. The first decision for a revision
// preserves its ordering evidence even if the same scan repeats it.
func (p Plan) committedRevisions(count int) (ids, revisions []string, state map[[2]string]string) {
	state = map[[2]string]string{}
	for _, page := range p.Pages[:count] {
		for _, d := range page.Actions {
			// Export omits revision labels for the entire conflict set.
			label := ""
			switch {
			case d.Relation == "stale":
				label = "stale"
			case p.Version != planVersion && d.Write == "repeat":
				label = "unverified"
			}
			for _, rev := range append([]string{d.Revision}, d.Conflicting...) {
				key := [2]string{d.ID, rev}
				if _, ok := state[key]; ok {
					continue
				}
				state[key] = label
				ids, revisions = append(ids, d.ID), append(revisions, rev)
			}
		}
	}
	return ids, revisions, state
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
		if p.Connector != connector(p.Query) || p.Query.Scope != e.DB.Scope || p.Digest != p.digest() || p.ID != id || len(p.Pages) == 0 {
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
		ids, revisions, state := p.committedRevisions(count)
		// LIMIT keeps one unique-index lookup per revision at any export size.
		rows, err := tx.Query(ctx, `select o.payload
			from unnest($1::text[], $2::text[]) w(record_id, revision)
			left join lateral (
				select payload from alnico.observations
				where record_id = w.record_id and revision = w.revision limit 1
			) o on true
			order by w.record_id, w.revision`, ids, revisions)
		if err != nil {
			return err
		}
		defer rows.Close()
		conflicts := make(map[string]bool, len(out.Report.Conflicts))
		for _, id := range out.Report.Conflicts {
			conflicts[id] = true
		}
		latest := map[string]int64{}
		for rows.Next() {
			var o Observation
			if err := rows.Scan(&o); err != nil {
				return err
			}
			if o.Scope != e.DB.Scope || (o.RevisionKey() != o.Revision && contract.Digest(o.Refund) != o.Revision) {
				return errors.New("invalid stored observation")
			}
			o.Conflict = conflicts[o.Record.ID]
			if o.ProviderRevision > 0 && !o.Conflict {
				o.RevisionState = state[[2]string{o.Record.ID, o.Revision}]
				latest[o.Record.ID] = max(latest[o.Record.ID], o.ProviderRevision)
			}
			out.Observations = append(out.Observations, o)
		}
		// An earlier page can be superseded by a later committed page.
		// Keep the comparison local to this run so future scans cannot change it.
		for i := range out.Observations {
			o := &out.Observations[i]
			if o.ProviderRevision < latest[o.Record.ID] {
				o.RevisionState = "stale"
			}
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
	m := Manifest{Version: "evidence/1", Connector: connector(r.Query), Query: r.Query, ID: r.ID, Partial: r.Partial(), Coverage: r.Coverage, Files: map[string]string{}}
	files := map[string]any{"report.json": r, "observations.json": e.Observations}
	if e.IncludeBeryl {
		files["beryl.json"] = e.portableRefunds()
	}
	if e.Payouts != nil {
		files["payouts.json"] = e.Payouts
	}
	for name, v := range files {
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
