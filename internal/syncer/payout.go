package syncer

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"

	"github.com/living-metal/alnico/internal/contract"
)

const payoutFormat = "payout_reconciliation.itemized.7"

var payoutID = regexp.MustCompile(`^po_[A-Za-z0-9]+$`)

// The caller supplies the scope of the report run. The digest binds this
// declaration to the exact CSV bytes, independently of the refund scan.
type ReportSource struct {
	Scope      contract.Scope `json:"scope"`
	Type       string         `json:"report_type"`
	RunID      string         `json:"report_run_id"`
	PayoutType string         `json:"payout_type"`
	SHA256     string         `json:"sha256"`
}
type Membership struct {
	ObservationID string `json:"observation_id"`
	RefundID      string `json:"refund_id"`
	Status        string `json:"status"`
	PayoutID      string `json:"payout_id,omitempty"`
	Transaction   string `json:"balance_transaction_id,omitempty"`
	Row           int    `json:"csv_row,omitempty"`
	Ambiguous     bool   `json:"ambiguous_source,omitempty"`
}
type PayoutEvidence struct {
	Source ReportSource `json:"source"`
	Links  []Membership `json:"memberships"`
}

// AttachPayouts supplements a single export. It never changes the approved
// plan, imported revisions or coverage, even if a later report differs.
func (e *Evidence) AttachPayouts(meta, data []byte) error {
	var src ReportSource
	if contract.Decode(meta, &src) != nil || src.Type != payoutFormat || src.RunID == "" || src.PayoutType == "" || src.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		return errors.New("invalid payout report metadata or checksum")
	}
	if src.Scope != e.Report.Query.Scope || src.Scope.Provider != "stripe" || src.Scope.Environment != "test" {
		return errors.New("payout report scope mismatch")
	}
	r := csv.NewReader(bytes.NewReader(data))
	cols, err := r.Read()
	if err != nil || !slices.Equal(cols, []string{"automatic_payout_id", "balance_transaction_id", "source_id", "reporting_category", "currency", "gross"}) {
		return errors.New("unexpected payout report columns")
	}
	type item struct {
		payout, txn, currency, gross string
		row                          int
		category                     string
		count                        int
	}
	byRefund := map[string]item{}
	transactions := map[string]int{}
	// A report can cover many unrelated sales. Index only this run's IDs.
	for _, o := range e.Observations {
		if o.Scope != src.Scope {
			return errors.New("observation scope mismatch")
		}
		byRefund[o.Record.ID] = item{}
		transactions[o.BalanceTransaction] = 0
	}
	for n := 2; ; n++ {
		row, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("invalid payout report row %d", n)
		}
		if _, ok := transactions[row[1]]; ok {
			transactions[row[1]]++
		}
		// Count every category so a reversal cannot hide behind a refund.
		if prev, ok := byRefund[row[2]]; ok {
			byRefund[row[2]] = item{payout: row[0], txn: row[1], category: row[3], currency: row[4], gross: row[5], row: n, count: prev.count + 1}
		}
	}
	evidence := PayoutEvidence{Source: src, Links: []Membership{}}
	for _, o := range e.Observations {
		link := Membership{ObservationID: o.ID, RefundID: o.Record.ID, Status: "unknown"}
		m := byRefund[o.Record.ID]
		link.Ambiguous = m.count > 1
		// The source ID and automatic payout ID establish the link. Check
		// the transaction and exact USD amount only as consistency conditions.
		if src.PayoutType == "automatic" && m.count == 1 && m.category == "refund" && payoutID.MatchString(m.payout) &&
			m.txn != "" && m.txn == o.BalanceTransaction && transactions[m.txn] == 1 &&
			m.currency == "usd" && o.Currency == "USD" && o.Amount != nil && m.gross == fmt.Sprintf("-%d.%02d", *o.Amount/100, *o.Amount%100) {
			link.Status, link.PayoutID, link.Transaction, link.Row = "assigned", m.payout, m.txn, m.row
		}
		evidence.Links = append(evidence.Links, link)
	}
	e.Payouts = &evidence
	return nil
}
