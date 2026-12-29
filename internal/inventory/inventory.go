// Package inventory reads a caller-supplied inventory. A nil file means initial import.
package inventory

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/living-metal/alnico/internal/contract"
)

type Row struct {
	contract.Record
	Source        string `json:"source"`
	EventID       string `json:"provider_event_id,omitempty"`
	ObservationID string `json:"observation_id,omitempty"`
}
type Coverage struct {
	contract.Window
	Resource string `json:"resource"`
	Status   string `json:"status"`
}
type File struct {
	Version  string           `json:"schema_version"`
	Scope    contract.Scope   `json:"scope"`
	Captured contract.Instant `json:"captured_at"`
	Coverage Coverage         `json:"coverage"`
	Rows     []Row            `json:"rows"`
}

func Parse(data []byte, s contract.Scope) (*File, error) {
	if data == nil {
		return nil, nil
	}
	var f File
	if err := contract.Decode(data, &f); err != nil {
		return nil, err
	}
	if f.Version != "inventory/1" {
		return nil, errors.New("schema_version: unsupported inventory")
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if f.Scope != s {
		return nil, errors.New("scope: inventory mismatch")
	}
	if f.Captured.IsZero() {
		return nil, errors.New("captured_at: required")
	}
	if err := f.Coverage.Validate(); err != nil {
		return nil, fmt.Errorf("coverage.%w", err)
	}
	if f.Coverage.Resource != "refund" || (f.Coverage.Status != "complete" && f.Coverage.Status != "incomplete") {
		return nil, errors.New("coverage: invalid resource or status")
	}
	if f.Rows == nil {
		return nil, errors.New("rows: expected array")
	}
	seen := map[string]Row{}
	for i, r := range f.Rows {
		if err := r.Validate(s); err != nil {
			return nil, fmt.Errorf("rows[%d].%w", i, err)
		}
		switch r.Source {
		case "webhook":
			if strings.TrimSpace(r.EventID) == "" {
				return nil, fmt.Errorf("rows[%d].provider_event_id: required", i)
			}
		case "provider_api", "fee_file":
		default:
			return nil, fmt.Errorf("rows[%d].source: unsupported", i)
		}
		if r.ObservationID != "" {
			if prev, ok := seen[r.ObservationID]; ok && (prev.ID != r.ID || prev.Kind != r.Kind || prev.Source != r.Source || prev.EventID != r.EventID || *prev.Amount != *r.Amount) {
				return nil, fmt.Errorf("rows[%d].observation_id: conflicting reuse", i)
			}
			seen[r.ObservationID] = r
		}
	}
	return &f, nil
}

// RefundIndex belongs to one validated inventory. Keep source row positions
// so reviewed webhook evidence stays in file order even on reordered pages.
type RefundIndex struct {
	file *File
	byID map[string][]int
}

func (f *File) Refunds() *RefundIndex {
	if f == nil {
		return nil
	}
	idx := &RefundIndex{file: f, byID: make(map[string][]int)}
	for i, row := range f.Rows {
		if row.Kind != "refund" || row.Scope != f.Scope {
			continue
		}
		positions := idx.byID[row.ID]
		if row.Source == "webhook" {
			positions = append(positions, i)
		}
		idx.byID[row.ID] = positions
	}
	return idx
}

func (idx *RefundIndex) Status(r contract.Record) string {
	if idx == nil {
		return "initial"
	}
	if _, ok := idx.byID[r.ID]; ok && r.Kind == "refund" && r.Scope == idx.file.Scope {
		return "present"
	}
	return "absent"
}

func (idx *RefundIndex) Webhooks(ids map[string]bool) []Row {
	if idx == nil {
		return nil
	}
	var positions []int
	for id := range ids {
		positions = append(positions, idx.byID[id]...)
	}
	slices.Sort(positions)
	var rows []Row
	for _, i := range positions {
		rows = append(rows, idx.file.Rows[i])
	}
	return rows
}
