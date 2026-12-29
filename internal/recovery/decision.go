// Package recovery compares provider revisions independently of inventory and visibility.
package recovery

import (
	"slices"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
)

type Decision struct {
	ID          string   `json:"record_id"`
	Revision    string   `json:"revision"`
	Inventory   string   `json:"inventory"`
	Write       string   `json:"action"`
	Relation    string   `json:"relation,omitempty"`
	Conflicting []string `json:"conflicting_revisions,omitempty"`
}

type Version struct {
	Stored   string
	Order    int64
	Conflict bool
}

// Index is local to one validated scope and resource. Keep the first revision
// distinct from conflicting evidence so a repeat cannot silently resolve it.
type Index map[string]map[string]Version

func (idx Index) Decide(f *inventory.File, r contract.Record, rev string, order int64) Decision {
	d := Decision{ID: r.ID, Revision: rev, Inventory: "initial", Write: "import"}
	if f != nil {
		d.Inventory = "absent"
		for _, row := range f.Rows {
			if row.Scope == r.Scope && row.Kind == r.Kind && row.ID == r.ID {
				d.Inventory = "present"
				break
			}
		}
	}
	versions := idx[r.ID]
	if versions == nil {
		versions = map[string]Version{}
		idx[r.ID] = versions
	}
	// The synthetic source uses positive monotonic revisions. Without one,
	// compare content for equality only. Arrival order never decides a winner.
	var highest int64
	var unresolved, unordered, reused bool
	for key, prior := range versions {
		unresolved = unresolved || prior.Conflict
		unordered = unordered || prior.Order == 0
		reused = reused || (key != rev && prior.Order == order)
		highest = max(highest, prior.Order)
	}
	if prior, found := versions[rev]; found {
		d.Revision = prior.Stored
		d.Write = "repeat"
	} else {
		if len(versions) > 0 {
			switch {
			case order == 0 || unordered:
				d.Write, d.Relation = "conflict", "unordered"
			case reused:
				d.Write, d.Relation = "conflict", "reused_revision"
			case order < highest:
				d.Relation = "stale"
			default:
				d.Relation = "newer"
			}
		}
		versions[rev] = Version{Stored: rev, Order: order, Conflict: d.Write == "conflict"}
	}
	// Bind the exact evidence to the page, even if a later scan only sees
	// the original value. Future changes must not rewrite this export.
	if unresolved || d.Write == "conflict" {
		for _, v := range versions {
			d.Conflicting = append(d.Conflicting, v.Stored)
		}
		slices.Sort(d.Conflicting)
	}
	return d
}

func Unconfirmed(f *inventory.File, seen []Decision) []string {
	missing := map[string]bool{}
	if f != nil {
		for _, row := range f.Rows {
			if row.Kind == "refund" {
				missing[row.ID] = true
			}
		}
	}
	for _, d := range seen {
		delete(missing, d.ID)
	}
	ids := make([]string, 0, len(missing))
	for id := range missing {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

type Interval struct {
	contract.Window
	Status string `json:"status"`
}

// Coverage requires an explicit source interval as well as terminal traversal.
// A zero visibility bound proves nothing, even for a terminal page.
func Coverage(w contract.Window, from, through contract.Instant, terminal bool) []Interval {
	var out []Interval
	add := func(end contract.Instant, status string) {
		if end.After(w.End.Time) {
			end = w.End
		}
		if w.Start.Before(end.Time) {
			out = append(out, Interval{contract.Window{Start: w.Start, End: end}, status})
			w.Start = end
		}
	}
	if !from.IsZero() {
		add(from, "unavailable")
		if terminal {
			add(through, "covered")
		}
	}
	add(w.End, "unknown")
	return out
}
