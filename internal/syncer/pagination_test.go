package syncer

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
)

func TestUnsafePagination(t *testing.T) {
	for _, fault := range []string{"repeat", "cycle", "empty", "invalid last row", "expired"} {
		t.Run(fault, func(t *testing.T) {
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
			calls := 0
			e.Read = func(ctx context.Context, q contract.Request, cursor string) (provider.Page, error) {
				calls++
				if calls > 3 {
					t.Fatal("unbounded traversal")
				}
				if cursor == "" {
					return src.Read(ctx, q, cursor)
				}
				page, err := src.Read(ctx, q, "page-1")
				switch fault {
				case "repeat":
					page.Next = cursor
				case "cycle":
					page.Next = "private"
					if cursor == "private" {
						page.Next = "page-1"
					}
				case "empty":
					page.Next = "private"
					page.Records = []provider.Refund{}
				case "invalid last row":
					page.Records = append(page.Records, provider.Refund{})
				case "expired":
					return provider.Page{}, provider.ErrCursor
				}
				return page, err
			}
			if _, err := e.Preview(ctx, q); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
			calls = 0
			r, err := e.Apply(ctx, p, p.Digest, "")
			if err == nil || r.Checkpoint != 15 || r.Complete || r.Imports != 1 || r.Coverage[0].Status != "unknown" || strings.Contains(err.Error(), "private") {
				t.Fatal(r, err)
			}
			out, err := e.Export(ctx, p.ID)
			if err != nil || len(out.Observations) != 1 || out.Report.Checkpoint != 15 || out.Report.Complete {
				t.Fatal(out, err)
			}
		})
	}
}

func TestDistinctLookupIDs(t *testing.T) {
	e, q, src := setup(t)
	src.Limit = 2
	a := src.Records[0]
	b := a
	b.ID = "second"
	changed := a
	changed.Status = "changed"
	src.Records = []provider.Refund{a, b, a, b, changed}
	pages, ids, err := e.readPages(t.Context(), q)
	if err != nil || len(pages) != 3 || !slices.Equal(ids, []string{a.ID, b.ID}) {
		t.Fatal(pages, ids, err)
	}
	p, _ := scan(t.Context(), t, e, q)
	var got []string
	for _, page := range p.Pages {
		for _, d := range page.Actions {
			got = append(got, d.ID+" "+d.Write)
		}
	}
	if !slices.Equal(got, []string{a.ID + " import", "second import", a.ID + " repeat", "second repeat", a.ID + " conflict"}) {
		t.Fatal(got)
	}
	// Repeated records still count toward the plan limit.
	a.ID = strings.Repeat("x", 1<<20)
	src.Records = []provider.Refund{a, a, a, a, a}
	if _, _, err = e.readPages(t.Context(), q); err == nil || !strings.Contains(err.Error(), "plan too large") {
		t.Fatal(err)
	}
}
