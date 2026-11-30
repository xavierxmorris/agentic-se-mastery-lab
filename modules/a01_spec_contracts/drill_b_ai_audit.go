package a01spec

import (
	"encoding/json"
	"strconv"
	"strings"
)

// QuoteSummary is the normalized aggregate result for a single quote in a batch.
type QuoteSummary struct {
	QuoteID    string
	TenantID   string
	TotalCents int64
	Currency   string
}

type aiQuoteBatchWire struct {
	Quotes []aiQuoteWire `json:"quotes"`
}

type aiQuoteWire struct {
	QuoteID  string            `json:"quote_id"`
	TenantID string            `json:"tenant_id"`
	Items    []aiQuoteItemWire `json:"items"`
}

type aiQuoteItemWire struct {
	SKU              string `json:"sku"`
	Quantity         int64  `json:"quantity"`
	UnitPriceDecimal string `json:"unit_price_decimal"`
	Currency         string `json:"currency"`
}

// ParseBatchQuotes parses a JSON batch of OrderPulse quotes and returns normalized summaries.
//
// AUDIT TARGET (Drill B): This starter contains plausible AI-generated code with multiple
// subtle production defects. Identify and eliminate every violation of the module spec:
//   - Wire schema: {"quotes":[{"quote_id":"...","tenant_id":"...","items":[{"sku":"...","quantity":2,"unit_price_decimal":"19.99","currency":"usd"}]}]}
//   - Must use Go 1.27 encoding/json/v2 with strict rejection of unknown fields, duplicate keys,
//     and invalid UTF-8 (never legacy encoding/json).
//   - Must convert unit_price_decimal strings into exact integer cents with ZERO floating-point math.
//   - Must fail closed on empty batches, blank fields, duplicate quote IDs, invalid prices/quantities/currencies,
//     mixed currencies within a quote, and int64 overflow.
//   - Must return QuoteSummary slices deterministically sorted by QuoteID ascending.
func ParseBatchQuotes(raw []byte) ([]QuoteSummary, error) {
	var batch aiQuoteBatchWire
	if err := json.Unmarshal(raw, &batch); err != nil {
		return nil, err
	}

	summaries := make([]QuoteSummary, 0, len(batch.Quotes))
	for _, q := range batch.Quotes {
		if strings.TrimSpace(q.QuoteID) == "" || len(q.Items) == 0 {
			continue
		}

		var totalCents int64
		currency := ""
		valid := true
		for _, item := range q.Items {
			if item.Quantity <= 0 {
				valid = false
				break
			}
			priceFloat, err := strconv.ParseFloat(item.UnitPriceDecimal, 64)
			if err != nil || priceFloat < 0 {
				valid = false
				break
			}
			unitCents := int64(priceFloat * 100)
			totalCents += unitCents * item.Quantity
			if currency == "" {
				currency = strings.ToUpper(strings.TrimSpace(item.Currency))
			}
		}
		if !valid {
			continue
		}

		summaries = append(summaries, QuoteSummary{
			QuoteID:    strings.TrimSpace(q.QuoteID),
			TenantID:   strings.ToLower(strings.TrimSpace(q.TenantID)),
			TotalCents: totalCents,
			Currency:   currency,
		})
	}

	return summaries, nil
}
