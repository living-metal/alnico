package syncer

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/living-metal/alnico/internal/contract"
	"github.com/living-metal/alnico/internal/provider"
	"github.com/living-metal/alnico/internal/store"
)

// The rehearsal builds this helper with both the candidate and the previous
// schema's client. Only the test binary can exit inside a page transaction.
func TestInterruptPage(t *testing.T) {
	point := os.Getenv("ALNICO_TEST_FAULT")
	if point == "" {
		t.Skip("run with scripts/restart.py")
	}
	page, err := strconv.Atoi(os.Getenv("ALNICO_TEST_PAGE"))
	if err != nil || page < 1 || (point != "before" && point != "after") {
		t.Fatal("invalid interruption")
	}
	var p Plan
	b, err := os.ReadFile("plan.json")
	if err != nil || json.Unmarshal(b, &p) != nil {
		t.Fatal("invalid test plan", err)
	}
	src, err := provider.Load(os.DirFS("."), func() time.Time { return p.Pages[0].AsOf.Time })
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(t.Context(), os.Getenv("ALNICO_DATABASE_URL"))
	if err != nil {
		t.Fatal("could not connect to rehearsal database")
	}
	e := Engine{DB: store.DB{Conn: conn, Scope: p.Query.Scope}, Read: src.Read}
	committed := 0
	_, err = e.apply(t.Context(), p, p.Digest, "", func(at string) {
		if at == point && committed+1 == page {
			os.Exit(71)
		}
		if at == "after" {
			committed++
		}
	})
	t.Fatal("missed interruption", err)
}

// Compile against the historic types, not a reconstruction of their schema.
func TestReadRehearsalExport(t *testing.T) {
	if os.Getenv("ALNICO_TEST_READER") == "" {
		t.Skip("used by the compatibility rehearsal")
	}
	for name, target := range map[string]any{
		"manifest.json": &Manifest{}, "report.json": &Report{}, "observations.json": &[]Observation{},
	} {
		data, err := fs.ReadFile(os.DirFS("."), name)
		if err != nil || contract.Decode(data, target) != nil {
			t.Fatalf("cannot decode %s", name)
		}
		roundTrip, err := json.Marshal(target)
		if err != nil || !bytes.Equal(data, append(roundTrip, '\n')) {
			t.Fatalf("cannot round-trip %s", name)
		}
	}
}
