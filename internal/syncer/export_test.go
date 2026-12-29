package syncer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"testing"
	"time"
)

func TestEvidence(t *testing.T) {
	e, q, s := setup(t)
	ctx := t.Context()
	p, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.Apply(ctx, p, p.Digest, ""); err != nil {
		t.Fatal(err)
	}
	export, err := e.Export(ctx, p.ID)
	if err != nil || len(export.Observations) != 1 || !export.Report.Partial() {
		t.Fatal(export, err)
	}
	obs := export.Observations[0]
	if obs.ID == "" || obs.EventID != nil || obs.Channel != "provider_api" || obs.Record.ID != "rf_018" || *obs.Amount != 500 || obs.Currency != "USD" || obs.Observed.Sub(obs.Occurred.Time) != 19*time.Hour+30*time.Minute {
		t.Fatal(obs)
	}
	dir := t.TempDir() + "/evidence"
	if err = export.Write(dir); err != nil {
		t.Fatal(err)
	}
	if err = export.Write(dir); err == nil {
		t.Fatal("overwrote evidence")
	}
	raw, err := fs.ReadFile(os.DirFS(dir), "manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err = json.Unmarshal(raw, &m); err != nil || len(m.Files) != 2 || m.Query.Scope != q.Scope || !m.Partial {
		t.Fatal(m, err)
	}
	for _, name := range []string{"observations.json", "report.json"} {
		b, err := fs.ReadFile(os.DirFS(dir), name)
		if err != nil || m.Files[name] != fmt.Sprintf("%x", sha256.Sum256(b)) {
			t.Fatal(name, err)
		}
		for _, forbidden := range []string{"payout_17", "row_431", "cursor"} {
			if bytes.Contains(b, []byte(forbidden)) {
				t.Fatal("unexpected evidence", forbidden)
			}
		}
	}
	s.Now = func() time.Time { return q.End.Time }
	s.DenyUntil.Time = q.Start.Add(24 * time.Hour)
	next, err := e.Preview(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Apply(ctx, next, next.Digest, "")
	if err != nil || r.Imports != 0 || r.Repeats != 1 || r.Inventory["absent"] != 1 || r.Coverage[0].Status != "unavailable" {
		t.Fatal(r, err)
	}
	again, err := e.Export(ctx, next.ID)
	if err != nil || len(again.Observations) != 1 || again.Observations[0].ID != obs.ID {
		t.Fatal(again, err)
	}
	e.DB.Scope.Account = "other"
	if _, err = e.Export(ctx, p.ID); err == nil {
		t.Fatal("cross-account export")
	}
}
