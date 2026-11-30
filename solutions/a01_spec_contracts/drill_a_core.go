package a01spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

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

func normalizeCurrency(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 3 {
		return "", fmt.Errorf("%w: %q must be 3 ASCII letters", ErrInvalidCurrency, raw)
	}
	var out [3]byte
	for i := range 3 {
		b := trimmed[i]
		switch {
		case b >= 'A' && b <= 'Z':
			out[i] = b
		case b >= 'a' && b <= 'z':
			out[i] = b - ('a' - 'A')
		default:
			return "", fmt.Errorf("%w: %q contains non-ASCII letter", ErrInvalidCurrency, raw)
		}
	}
	return string(out[:]), nil
}

// NewMoney constructs a validated Money value.
func NewMoney(cents int64, currency string) (Money, error) {
	cur, err := normalizeCurrency(currency)
	if err != nil {
		return Money{}, err
	}
	if cents < 0 {
		return Money{}, fmt.Errorf("negative money amount: %d", cents)
	}
	return Money{cents: cents, currency: cur}, nil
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
func (m Money) Add(other Money) (Money, error) {
	if _, err := normalizeCurrency(m.currency); err != nil {
		return Money{}, err
	}
	if _, err := normalizeCurrency(other.currency); err != nil {
		return Money{}, err
	}
	if m.currency != other.currency {
		return Money{}, fmt.Errorf("%w: %s vs %s", ErrMixedCurrency, m.currency, other.currency)
	}
	if m.cents < 0 || other.cents < 0 {
		return Money{}, fmt.Errorf("negative money operand: %d, %d", m.cents, other.cents)
	}
	if other.cents > math.MaxInt64-m.cents {
		return Money{}, fmt.Errorf("%w: %d + %d", ErrMoneyOverflow, m.cents, other.cents)
	}
	return Money{cents: m.cents + other.cents, currency: m.currency}, nil
}

// Mul multiplies Money by a strictly positive quantity with int64 overflow protection.
func (m Money) Mul(qty int64) (Money, error) {
	if _, err := normalizeCurrency(m.currency); err != nil {
		return Money{}, err
	}
	if qty <= 0 {
		return Money{}, fmt.Errorf("%w: %d", ErrInvalidQuantity, qty)
	}
	if m.cents < 0 {
		return Money{}, fmt.Errorf("negative money operand: %d", m.cents)
	}
	if m.cents > 0 && qty > math.MaxInt64/m.cents {
		return Money{}, fmt.Errorf("%w: %d * %d", ErrMoneyOverflow, m.cents, qty)
	}
	return Money{cents: m.cents * qty, currency: m.currency}, nil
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

type wireOrderLine struct {
	SKU            string `json:"sku"`
	Quantity       int64  `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
	Currency       string `json:"currency"`
}

type wireOrderCommand struct {
	OrderID  string          `json:"order_id"`
	TenantID string          `json:"tenant_id"`
	Lines    []wireOrderLine `json:"lines"`
	Tags     []string        `json:"tags"`
}

type canonicalOrderLine struct {
	Currency       string `json:"currency"`
	Quantity       int64  `json:"quantity"`
	SKU            string `json:"sku"`
	UnitPriceCents int64  `json:"unit_price_cents"`
}

type canonicalOrderCommand struct {
	Lines    []canonicalOrderLine `json:"lines"`
	OrderID  string               `json:"order_id"`
	Tags     []string             `json:"tags"`
	TenantID string               `json:"tenant_id"`
}

func normalizeTags(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	out := make([]string, 0, len(raw))
	for _, tag := range raw {
		trimmed := strings.TrimSpace(tag)
		if trimmed == "" {
			return nil, ErrBlankTag
		}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return out, nil
}

// Total computes the exact sum of (line.UnitPrice * line.Quantity) across all lines.
func (c OrderCommand) Total() (Money, error) {
	if len(c.Lines) == 0 {
		return Money{}, ErrEmptyLines
	}
	total, err := NewMoney(0, c.Lines[0].UnitPrice.Currency())
	if err != nil {
		return Money{}, err
	}
	for _, line := range c.Lines {
		lineTotal, err := line.UnitPrice.Mul(line.Quantity)
		if err != nil {
			return Money{}, err
		}
		total, err = total.Add(lineTotal)
		if err != nil {
			return Money{}, err
		}
	}
	return total, nil
}

// CanonicalJSON serializes the OrderCommand deterministically using Go 1.27 encoding/json/v2.
func (c OrderCommand) CanonicalJSON() ([]byte, error) {
	orderID := strings.TrimSpace(c.OrderID)
	if orderID == "" {
		return nil, fmt.Errorf("%w: order_id", ErrBlankField)
	}
	tenantID := strings.ToLower(strings.TrimSpace(c.TenantID))
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant_id", ErrBlankField)
	}
	if _, err := c.Total(); err != nil {
		return nil, err
	}

	canonLines := make([]canonicalOrderLine, len(c.Lines))
	for i, line := range c.Lines {
		sku := strings.TrimSpace(line.SKU)
		if sku == "" {
			return nil, fmt.Errorf("%w: lines[%d].sku", ErrBlankField, i)
		}
		cur, err := normalizeCurrency(line.UnitPrice.Currency())
		if err != nil {
			return nil, err
		}
		canonLines[i] = canonicalOrderLine{
			Currency:       cur,
			Quantity:       line.Quantity,
			SKU:            sku,
			UnitPriceCents: line.UnitPrice.Cents(),
		}
	}

	tags, err := normalizeTags(c.Tags)
	if err != nil {
		return nil, err
	}

	payload := canonicalOrderCommand{
		Lines:    canonLines,
		OrderID:  orderID,
		Tags:     tags,
		TenantID: tenantID,
	}
	return json.Marshal(payload, json.Deterministic(true))
}

// Fingerprint returns the lowercase hex-encoded SHA-256 digest of CanonicalJSON().
func (c OrderCommand) Fingerprint() (string, error) {
	canon, err := c.CanonicalJSON()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// ParseOrderCommand strictly parses raw JSON using Go 1.27 encoding/json/v2 with
// json.RejectUnknownMembers(true).
func ParseOrderCommand(raw []byte) (OrderCommand, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return OrderCommand{}, fmt.Errorf("%w: expected JSON object", ErrInvalidJSON)
	}

	var wire wireOrderCommand
	if err := json.Unmarshal(trimmed, &wire, json.RejectUnknownMembers(true)); err != nil {
		return OrderCommand{}, fmt.Errorf("%w: %v", ErrInvalidJSON, err)
	}

	orderID := strings.TrimSpace(wire.OrderID)
	if orderID == "" {
		return OrderCommand{}, fmt.Errorf("%w: order_id", ErrBlankField)
	}
	tenantID := strings.ToLower(strings.TrimSpace(wire.TenantID))
	if tenantID == "" {
		return OrderCommand{}, fmt.Errorf("%w: tenant_id", ErrBlankField)
	}
	if len(wire.Lines) == 0 {
		return OrderCommand{}, ErrEmptyLines
	}

	lines := make([]OrderLine, len(wire.Lines))
	for i, wl := range wire.Lines {
		sku := strings.TrimSpace(wl.SKU)
		if sku == "" {
			return OrderCommand{}, fmt.Errorf("%w: lines[%d].sku", ErrBlankField, i)
		}
		if wl.Quantity <= 0 {
			return OrderCommand{}, fmt.Errorf("%w: lines[%d].quantity=%d", ErrInvalidQuantity, i, wl.Quantity)
		}
		price, err := NewMoney(wl.UnitPriceCents, wl.Currency)
		if err != nil {
			return OrderCommand{}, fmt.Errorf("lines[%d]: %w", i, err)
		}
		lines[i] = OrderLine{
			SKU:       sku,
			Quantity:  wl.Quantity,
			UnitPrice: price,
		}
	}

	tags, err := normalizeTags(wire.Tags)
	if err != nil {
		return OrderCommand{}, err
	}

	cmd := OrderCommand{
		OrderID:  orderID,
		TenantID: tenantID,
		Lines:    lines,
		Tags:     tags,
	}
	if _, err := cmd.Total(); err != nil {
		return OrderCommand{}, err
	}
	return cmd, nil
}
