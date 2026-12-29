// Package contract defines scoped refund profiles.
package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Scope struct {
	Tenant      string `json:"tenant_id"`
	Environment string `json:"environment"`
	Provider    string `json:"provider"`
	Account     string `json:"account_id"`
}

func (s Scope) Validate() error {
	for _, f := range []struct{ name, value string }{{"tenant_id", s.Tenant}, {"environment", s.Environment}, {"provider", s.Provider}, {"account_id", s.Account}} {
		if f.value == "" || strings.TrimSpace(f.value) != f.value {
			return fmt.Errorf("scope.%s: required", f.name)
		}
	}
	return nil
}

// Instant accepts explicit offsets without silently truncating fractional digits.
type Instant struct{ time.Time }

var timestamp = regexp.MustCompile(`^"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{1,9})?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])"$`)

func (i *Instant) UnmarshalJSON(b []byte) error {
	if !timestamp.Match(b) || i.Time.UnmarshalJSON(b) != nil {
		return errors.New("invalid timestamp: expected RFC3339 with at most 9 fractional digits")
	}
	return nil
}

type Window struct {
	Start Instant `json:"start"`
	End   Instant `json:"end_exclusive"`
}

func (w Window) Validate() error {
	if w.Start.IsZero() {
		return errors.New("start: required")
	}
	if !w.Start.Before(w.End.Time) {
		return errors.New("end_exclusive: must follow start")
	}
	return nil
}
func (w Window) Contains(i Instant) bool { return !i.Before(w.Start.Time) && i.Before(w.End.Time) }

type Request struct {
	Scope     Scope  `json:"scope"`
	Resource  string `json:"resource"`
	TimeField string `json:"time_field"`
	Window
}

func (q Request) Validate() error {
	if err := q.Scope.Validate(); err != nil {
		return err
	}
	if q.Resource != "refund" {
		return errors.New("resource: expected refund")
	}
	if q.Scope.Provider == "stripe" {
		if q.Scope.Environment != "test" || q.TimeField != "created_at" || q.Start.Unix() < 0 || q.Start.Nanosecond() != 0 || q.End.Nanosecond() != 0 {
			return errors.New("expected Stripe test mode and whole-second created_at bounds")
		}
	} else if q.TimeField != "occurred_at" {
		return errors.New("time_field: expected occurred_at")
	}
	return q.Window.Validate()
}

func Decode(data []byte, dst any) error {
	if !json.Valid(data) {
		return errors.New("invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var typ *json.UnmarshalTypeError
		if errors.As(err, &typ) {
			return fmt.Errorf("%s: invalid value", typ.Field)
		}
		return err
	}
	return nil
}
func ParseRequest(data []byte) (Request, error) {
	var q Request
	if err := Decode(data, &q); err != nil {
		return Request{}, err
	}
	return q, q.Validate()
}

type Record struct {
	Scope    Scope  `json:"scope"`
	Kind     string `json:"kind"`
	ID       string `json:"record_id"`
	Amount   *int64 `json:"amount_minor"`
	Currency string `json:"currency"`
}

func (r Record) Validate(s Scope) error {
	if r.Scope != s {
		return errors.New("scope: mismatched record")
	}
	if strings.TrimSpace(r.ID) == "" {
		return errors.New("record_id: required")
	}
	switch r.Kind {
	case "refund", "sale", "fee":
	default:
		return errors.New("kind: unsupported")
	}
	if r.Amount == nil || *r.Amount < 0 || *r.Amount > 9007199254740991 {
		return errors.New("amount_minor: invalid magnitude")
	}
	if r.Currency != "USD" {
		return errors.New("currency: expected USD")
	}
	return nil
}

// All inputs are validated JSON values with deterministic struct encodings.
func Digest(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
