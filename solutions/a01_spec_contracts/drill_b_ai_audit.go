package a01spec

import (
	"bytes"
	"cmp"
	"encoding/json/v2"
	"fmt"
	"math"
	"slices"
	"strings"
)

// QuoteSummary is the normalized aggregate result for a single quote in a batch.
type QuoteSummary struct {
	QuoteID    string
	TenantID   string
	TotalCents int64
	Currency   string
}

type quoteBatchWire struct {
	Quotes []quoteWire `json:"quotes"`
}

type quoteWire struct {
	QuoteID  string          `json:"quote_id"`
	TenantID string          `json:"tenant_id"`
	Items    []quoteItemWire `json:"items"`
}

type quoteItemWire struct {
	SKU              string `json:"sku"`
	Quantity         int64  `json:"quantity"`
	UnitPriceDecimal string `json:"unit_price_decimal"`
	Currency         string `json:"currency"`
}

// parseDecimalCents converts an unsigned decimal string with up to 2 fractional digits
// (e.g. "19.99", "0.29", "15", "4.5") into exact integer cents with zero floating-point math.
func parseDecimalCents(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty unit_price_decimal", ErrBlankField)
	}

	wholePart, fracPart, hasDot := strings.Cut(s, ".")
	if wholePart == "" {
		return 0, fmt.Errorf("invalid decimal %q: missing integer digits", raw)
	}
	if hasDot && (len(fracPart) == 0 || len(fracPart) > 2) {
		return 0, fmt.Errorf("invalid decimal %q: must have 1 or 2 fractional digits", raw)
	}

	var dollars int64
	for i := range len(wholePart) {
		b := wholePart[i]
		if b < '0' || b > '9' {
			return 0, fmt.Errorf("invalid decimal %q: non-digit in integer part", raw)
		}
		d := int64(b - '0')
		if dollars > (math.MaxInt64-d)/10 {
			return 0, fmt.Errorf("%w: decimal %q exceeds int64", ErrMoneyOverflow, raw)
		}
		dollars = dollars*10 + d
	}

	var fracCents int64
	if hasDot {
		for i := range len(fracPart) {
			b := fracPart[i]
			if b < '0' || b > '9' {
				return 0, fmt.Errorf("invalid decimal %q: non-digit in fractional part", raw)
			}
		}
		if len(fracPart) == 1 {
			fracCents = int64(fracPart[0]-'0') * 10
		} else {
			fracCents = int64(fracPart[0]-'0')*10 + int64(fracPart[1]-'0')
		}
	}

	if dollars > (math.MaxInt64-fracCents)/100 {
		return 0, fmt.Errorf("%w: decimal %q exceeds int64 cents", ErrMoneyOverflow, raw)
	}
	return dollars*100 + fracCents, nil
}

// ParseBatchQuotes strictly parses a JSON batch of OrderPulse quotes using Go 1.27
// encoding/json/v2, exact integer decimal conversion, fail-closed validation, and
// deterministic output ordering sorted by QuoteID ascending.
func ParseBatchQuotes(raw []byte) ([]QuoteSummary, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: expected JSON object", ErrInvalidJSON)
	}

	var batch quoteBatchWire
	if err := json.Unmarshal(trimmed, &batch, json.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidJSON, err)
	}
	if len(batch.Quotes) == 0 {
		return nil, fmt.Errorf("%w: empty quote batch", ErrEmptyLines)
	}

	seenQuotes := make(map[string]struct{}, len(batch.Quotes))
	summaries := make([]QuoteSummary, 0, len(batch.Quotes))

	for qi, q := range batch.Quotes {
		quoteID := strings.TrimSpace(q.QuoteID)
		if quoteID == "" {
			return nil, fmt.Errorf("%w: quotes[%d].quote_id", ErrBlankField, qi)
		}
		if _, dup := seenQuotes[quoteID]; dup {
			return nil, fmt.Errorf("duplicate quote_id %q", quoteID)
		}
		seenQuotes[quoteID] = struct{}{}

		tenantID := strings.ToLower(strings.TrimSpace(q.TenantID))
		if tenantID == "" {
			return nil, fmt.Errorf("%w: quotes[%d].tenant_id", ErrBlankField, qi)
		}
		if len(q.Items) == 0 {
			return nil, fmt.Errorf("%w: quotes[%d].items", ErrEmptyLines, qi)
		}

		var total Money
		for ii, item := range q.Items {
			sku := strings.TrimSpace(item.SKU)
			if sku == "" {
				return nil, fmt.Errorf("%w: quotes[%d].items[%d].sku", ErrBlankField, qi, ii)
			}
			unitCents, err := parseDecimalCents(item.UnitPriceDecimal)
			if err != nil {
				return nil, fmt.Errorf("quotes[%d].items[%d]: %w", qi, ii, err)
			}
			unitPrice, err := NewMoney(unitCents, item.Currency)
			if err != nil {
				return nil, fmt.Errorf("quotes[%d].items[%d]: %w", qi, ii, err)
			}
			lineTotal, err := unitPrice.Mul(item.Quantity)
			if err != nil {
				return nil, fmt.Errorf("quotes[%d].items[%d]: %w", qi, ii, err)
			}
			if ii == 0 {
				total = lineTotal
			} else {
				total, err = total.Add(lineTotal)
				if err != nil {
					return nil, fmt.Errorf("quotes[%d].items[%d]: %w", qi, ii, err)
				}
			}
		}

		summaries = append(summaries, QuoteSummary{
			QuoteID:    quoteID,
			TenantID:   tenantID,
			TotalCents: total.Cents(),
			Currency:   total.Currency(),
		})
	}

	slices.SortFunc(summaries, func(a, b QuoteSummary) int {
		return cmp.Compare(a.QuoteID, b.QuoteID)
	})
	return summaries, nil
}
