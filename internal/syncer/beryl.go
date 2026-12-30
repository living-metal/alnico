package syncer

import "github.com/living-metal/alnico/internal/contract"

// BerylCandidate is the provisional wire shape shared with Bronze. An
// observation describes a provider object, never a new ledger posting.
const BerylCandidate = "beryl.observation/0.1"

type reference struct {
	Namespace string `json:"namespace"`
	ID        string `json:"id"`
}

type source struct {
	Provider string           `json:"provider"`
	Account  string           `json:"account_id"`
	Channel  string           `json:"channel"`
	EventID  *string          `json:"provider_event_id"`
	RecordID string           `json:"record_id"`
	Occurred contract.Instant `json:"occurred_at"`
	Observed contract.Instant `json:"observed_at"`
}
type alnicoDetails struct {
	Status   string `json:"status,omitempty"`
	Revision string `json:"revision"`
	Action   string `json:"action"`
}
type portable struct {
	Version     string                   `json:"schema_version"`
	ID          string                   `json:"observation_id"`
	Tenant      string                   `json:"tenant_id"`
	Environment string                   `json:"environment"`
	Source      source                   `json:"source"`
	Kind        string                   `json:"kind"`
	Direction   string                   `json:"direction"`
	Amount      *int64                   `json:"amount_minor"`
	Currency    string                   `json:"currency"`
	References  []reference              `json:"references"`
	Extensions  map[string]alnicoDetails `json:"extensions,omitempty"`
}

func (e Evidence) portableRefunds() []portable {
	rows := make([]portable, 0, len(e.Observations))
	for _, o := range e.Observations {
		// Generic readers may ignore Alnico extensions. Never rely on
		// an extension to distinguish an unresolved refund from a debit.
		eligible := o.Status == "succeeded" || (o.Scope.Provider == "synthetic" && o.Status == "")
		if o.Conflict || o.RevisionState != "" || !eligible {
			continue
		}
		refs := []reference{{"provider.sale", o.SaleID}}
		if o.BalanceTransaction != "" {
			refs = append(refs, reference{"provider.balance_transaction", o.BalanceTransaction})
		}
		rows = append(rows, portable{
			Version: BerylCandidate, ID: o.ID, Tenant: o.Scope.Tenant, Environment: o.Scope.Environment,
			Source: source{o.Scope.Provider, o.Scope.Account, o.Channel, o.EventID, o.Record.ID, o.Occurred, o.Observed},
			Kind:   o.Kind, Direction: "debit", Amount: o.Amount, Currency: o.Currency, References: refs,
			Extensions: map[string]alnicoDetails{"alnico": {Status: o.Status, Revision: o.Revision, Action: o.Action}},
		})
	}
	return rows
}
