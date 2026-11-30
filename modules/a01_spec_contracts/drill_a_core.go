package a01spec

import "errors"

// Sentinel errors forming the public contract for Module A01.
var (
	ErrNotImplemented  = errors.New("not implemented")
	ErrInvalidJSON     = errors.New("invalid json")
	ErrBlankField      = errors.New("blank required field")
	ErrInvalidCurrency = errors.New("invalid currency")
	ErrInvalidQuantity = errors.New("invalid quantity")
	ErrMixedCurrency   = errors.New("mixed currency")
	ErrMoneyOverflow   = errors.New("money arithmetic overflow")
	ErrEmptyLines      = errors.New("order has no lines")
	ErrBlankTag        = errors.New("blank tag")
)

// Money is an opaque monetary value represented in exact integer minor units (cents)
// paired with a normalized 3-letter uppercase ASCII ISO currency code.
type Money struct {
	cents    int64
	currency string
}

// NewMoney constructs a validated Money value.
//
// Contract:
//   - currency is trimmed and uppercased; it must be exactly 3 ASCII letters (A-Z),
//     otherwise return an error wrapping ErrInvalidCurrency.
//   - cents must be >= 0, otherwise return a non-nil error.
func NewMoney(cents int64, currency string) (Money, error) {
	return Money{}, ErrNotImplemented
}

// Cents returns the exact minor-unit amount.
func (m Money) Cents() int64 {
	return m.cents
}

// Currency returns the normalized 3-letter uppercase currency code.
func (m Money) Currency() string {
	return m.currency
}

// Add adds two Money values of the same currency with int64 overflow protection.
//
// Contract:
//   - Rejects uninitialized/invalid currencies with ErrInvalidCurrency.
//   - Rejects mismatched currencies with ErrMixedCurrency.
//   - Rejects signed int64 overflow with ErrMoneyOverflow.
func (m Money) Add(other Money) (Money, error) {
	return Money{}, ErrNotImplemented
}

// Mul multiplies Money by a strictly positive quantity with int64 overflow protection.
//
// Contract:
//   - Rejects uninitialized/invalid currency with ErrInvalidCurrency.
//   - Rejects qty <= 0 with ErrInvalidQuantity.
//   - Rejects signed int64 overflow with ErrMoneyOverflow.
func (m Money) Mul(qty int64) (Money, error) {
	return Money{}, ErrNotImplemented
}

// OrderLine represents a validated line item inside an OrderCommand.
type OrderLine struct {
	SKU       string
	Quantity  int64
	UnitPrice Money
}

// OrderCommand is the normalized domain representation of an OrderPulse intake command.
type OrderCommand struct {
	OrderID  string
	TenantID string
	Lines    []OrderLine
	Tags     []string
}

// Total computes the exact sum of (line.UnitPrice * line.Quantity) across all lines.
//
// Contract:
//   - Rejects empty Lines with ErrEmptyLines.
//   - Rejects mixed currencies with ErrMixedCurrency.
//   - Rejects non-positive quantities with ErrInvalidQuantity.
//   - Rejects int64 overflow with ErrMoneyOverflow.
func (c OrderCommand) Total() (Money, error) {
	return Money{}, ErrNotImplemented
}

// CanonicalJSON serializes the OrderCommand deterministically using Go 1.27 encoding/json/v2
// with json.Deterministic(true), normalized TenantID (trimmed lowercase), trimmed OrderID/SKUs,
// uppercase 3-letter currencies, and sorted/deduplicated non-blank Tags.
func (c OrderCommand) CanonicalJSON() ([]byte, error) {
	return nil, ErrNotImplemented
}

// Fingerprint returns the lowercase hex-encoded SHA-256 digest of CanonicalJSON().
func (c OrderCommand) Fingerprint() (string, error) {
	return "", ErrNotImplemented
}

// ParseOrderCommand strictly parses raw JSON using Go 1.27 encoding/json/v2 with
// json.RejectUnknownMembers(true) (which also rejects duplicate object keys, invalid UTF-8,
// and case-mismatched keys by default).
//
// Wire schema:
//
//	{
//	  "order_id": "ord-123",
//	  "tenant_id": "Acme",
//	  "lines": [
//	    {"sku": "WIDGET-1", "quantity": 2, "unit_price_cents": 1250, "currency": "usd"}
//	  ],
//	  "tags": ["rush", "vip"]
//	}
func ParseOrderCommand(raw []byte) (OrderCommand, error) {
	return OrderCommand{}, ErrNotImplemented
}
