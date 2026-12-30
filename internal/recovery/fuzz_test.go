package recovery

import (
	"testing"
	"time"

	"github.com/living-metal/alnico/internal/contract"
)

func FuzzCoverage(f *testing.F) {
	base := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).Unix()
	f.Add(base, int64(72*3600), base, true, base+57*3600, true, true)
	f.Add(base, int64(72*3600), base, true, base+72*3600, true, false)
	f.Add(base, int64(72*3600), base+24*3600, true, base+72*3600, true, true)
	f.Add(base, int64(72*3600), int64(0), false, base+72*3600, true, true)
	f.Add(base, int64(72*3600), base+96*3600, true, base+96*3600, true, true)
	f.Add(base, int64(1), base-10, true, base+10, true, true)

	f.Fuzz(func(t *testing.T, startSec, durSec, fromSec int64, hasFrom bool, throughSec int64, hasThrough, terminal bool) {
		// Clamp into a safe positive timestamp range so windows are valid RFC3339 intervals.
		const minSec = 0
		const maxSec = 4102444800 // 2100-01-01T00:00:00Z
		if startSec < minSec || startSec >= maxSec {
			startSec = minSec + (startSec&0x7fffffff)%(maxSec-minSec)
		}
		if durSec <= 0 {
			durSec = 1
		}
		if durSec > maxSec-startSec {
			durSec = maxSec - startSec
		}
		if durSec <= 0 {
			return
		}
		w := contract.Window{
			Start: contract.Instant{Time: time.Unix(startSec, 0).UTC()},
			End:   contract.Instant{Time: time.Unix(startSec+durSec, 0).UTC()},
		}
		var from, through contract.Instant
		if hasFrom {
			from = contract.Instant{Time: time.Unix(fromSec, 0).UTC()}
		}
		if hasThrough {
			through = contract.Instant{Time: time.Unix(throughSec, 0).UTC()}
		}

		out := Coverage(w, from, through, terminal)
		if len(out) == 0 {
			t.Fatal("empty coverage for non-empty window")
		}
		if !out[0].Start.Equal(w.Start.Time) || !out[len(out)-1].End.Equal(w.End.Time) {
			t.Fatalf("coverage %+v does not match window %+v", out, w)
		}

		order := map[string]int{"unavailable": 0, "covered": 1, "unknown": 2}
		lastRank := -1
		for i, iv := range out {
			if err := iv.Validate(); err != nil {
				t.Fatalf("interval %d invalid: %v", i, err)
			}
			rank, ok := order[iv.Status]
			if !ok {
				t.Fatalf("unexpected status %q", iv.Status)
			}
			if rank <= lastRank {
				t.Fatalf("non-monotonic or duplicate status order: %+v", out)
			}
			lastRank = rank
			if i > 0 && !out[i-1].End.Equal(iv.Start.Time) {
				t.Fatalf("gap or overlap between %+v and %+v", out[i-1], iv)
			}
			if iv.Status == "covered" {
				if !terminal || from.IsZero() {
					t.Fatalf("claimed covered without terminal/from: %+v", out)
				}
				if iv.Start.Before(from.Time) || iv.End.After(through.Time) {
					t.Fatalf("covered interval %+v exceeds [%v, %v)", iv, from, through)
				}
			}
		}

		if from.IsZero() && (len(out) != 1 || out[0].Status != "unknown") {
			t.Fatalf("zero from must leave entire window unknown, got %+v", out)
		}
		if !terminal {
			for _, iv := range out {
				if iv.Status == "covered" {
					t.Fatalf("non-terminal traversal claimed covered: %+v", out)
				}
			}
		}
		if !from.IsZero() && from.Before(w.End.Time) && (!terminal || through.Before(w.End.Time)) {
			if out[len(out)-1].Status != "unknown" {
				t.Fatalf("unproven tail must be unknown, got %+v", out)
			}
		}
	})
}
