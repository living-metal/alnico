package recovery

import (
	"encoding/json"
	"io/fs"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/inventory"
)

func TestDecisions(t *testing.T) {
	read := func(name string) []byte {
		b, e := fs.ReadFile(os.DirFS("../../testdata/payout-17"), name)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	q, err := contract.ParseRequest(read("request.json"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := inventory.Parse(read("inventory.json"), q.Scope)
	if err != nil {
		t.Fatal(err)
	}
	row := contract.Record{Scope: q.Scope, Kind: "refund", ID: "rf_018"}
	idx := Index{}
	if d := idx.Decide(nil, row, "a", 0); d.Inventory != "initial" || d.Write != "import" {
		t.Fatal(d)
	}
	idx = Index{}
	first := idx.Decide(f.Refunds(), row, "a", 0)
	repeat := idx.Decide(f.Refunds(), row, "a", 0)
	if first.Write != "import" || repeat.Write != "repeat" || repeat.Inventory != "absent" {
		t.Fatal(first, repeat)
	}
	first.Write = "repeat"
	if !reflect.DeepEqual(first, repeat) {
		t.Fatal("only write decision may change")
	}
	if idx.Decide(f.Refunds(), row, "b", 0).Write != "conflict" {
		t.Fatal("ambiguous revision")
	}
	f.Rows = append(f.Rows, inventory.Row{Record: row})
	if d := (Index{}).Decide(f.Refunds(), row, "a", 0); d.Write != "import" || d.Inventory != "present" {
		t.Fatal(d)
	}
	row.ID = "other"
	if d := idx.Decide(f.Refunds(), row, "a", 0); d.Inventory != "absent" || d.Write != "import" {
		t.Fatal(d)
	}
	if ids := Unconfirmed(f, []Decision{{ID: "other"}}); len(ids) != 1 || ids[0] != "rf_018" {
		t.Fatal(ids)
	}
	at := contract.Instant{Time: q.End.Add(-15 * time.Hour)}
	gaps := Coverage(q.Window, q.Start, at, true)
	if len(gaps) != 2 || gaps[1].Status != "unknown" {
		t.Fatal(gaps)
	}
	for name, v := range map[string]any{"plan": repeat, "report": gaps} {
		got, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if string(got)+"\n" != string(read("examples/"+name+".json")) {
			t.Errorf("%s: %s", name, got)
		}
	}
	if g := Coverage(q.Window, q.Start, q.End, false); len(g) != 1 || g[0].Status != "unknown" {
		t.Fatal(g)
	}
	if g := Coverage(q.Window, at, q.End, true); len(g) != 2 || g[0].Status != "unavailable" {
		t.Fatal(g)
	}
}
