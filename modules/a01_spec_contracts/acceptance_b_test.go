package a01spec

import (
	"errors"
	"slices"
	"testing"
)

func TestAcceptanceB_ParseBatchQuotesExactDecimalAndSorted(t *testing.T) {
	// Classic IEEE-754 float64 traps:
	//   int64(19.99 * 100) == 1998
	//   int64(0.29 * 100)  == 28
	//   90071992547409.93 exceeds 2^53 cents and loses precision in float64!
	raw := []byte(`{
		"quotes": [
			{
				"quote_id": " q-200 ",
				"tenant_id": " Beta-Co ",
				"items": [
					{"sku": "SKU-1", "quantity": 1, "unit_price_decimal": "0.29", "currency": "eur"},
					{"sku": "SKU-2", "quantity": 3, "unit_price_decimal": "19.99", "currency": "EUR"}
				]
			},
			{
				"quote_id": "q-100",
				"tenant_id": "ACME",
				"items": [
					{"sku": "BIG", "quantity": 1, "unit_price_decimal": "90071992547409.93", "currency": "usd"}
				]
			},
			{
				"quote_id": "q-150",
				"tenant_id": "Acme",
				"items": [
					{"sku": "WHOLE", "quantity": 2, "unit_price_decimal": "15", "currency": "USD"},
					{"sku": "TENTH", "quantity": 1, "unit_price_decimal": "4.5", "currency": "USD"}
				]
			}
		]
	}`)

	got, err := ParseBatchQuotes(raw)
	if err != nil {
		t.Fatalf("ParseBatchQuotes valid batch failed: %v", err)
	}

	want := []QuoteSummary{
		{QuoteID: "q-100", TenantID: "acme", TotalCents: 9007199254740993, Currency: "USD"},
		{QuoteID: "q-150", TenantID: "acme", TotalCents: 3450, Currency: "USD"},
		{QuoteID: "q-200", TenantID: "beta-co", TotalCents: 6026, Currency: "EUR"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseBatchQuotes() =\n  %+v\nwant:\n  %+v", got, want)
	}
}

func TestAcceptanceB_ParseBatchQuotesFailClosedAndStrictJSON(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{
			name: "unknown top-level field",
			raw:  []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"1.00","currency":"USD"}]}],"unexpected":1}`),
		},
		{
			name: "unknown item field",
			raw:  []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"1.00","currency":"USD","note":"hi"}]}]}`),
		},
		{
			name: "duplicate JSON key",
			raw:  []byte(`{"quotes":[{"quote_id":"q1","quote_id":"q2","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"1.00","currency":"USD"}]}]}`),
		},
		{
			name: "invalid UTF-8",
			raw:  []byte("{\"quotes\":[{\"quote_id\":\"q\xff\",\"tenant_id\":\"t1\",\"items\":[{\"sku\":\"A\",\"quantity\":1,\"unit_price_decimal\":\"1.00\",\"currency\":\"USD\"}]}]}"),
		},
		{
			name: "sub-cent 3 decimal places rejected",
			raw:  []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"1.005","currency":"USD"}]}]}`),
		},
		{
			name: "negative decimal rejected",
			raw:  []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"-5.00","currency":"USD"}]}]}`),
		},
		{
			name: "one bad quote in batch must fail entire batch (no silent skip)",
			raw: []byte(`{"quotes":[
				{"quote_id":"q1","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"10.00","currency":"USD"}]},
				{"quote_id":"q2","tenant_id":"t1","items":[{"sku":"B","quantity":0,"unit_price_decimal":"5.00","currency":"USD"}]}
			]}`),
		},
		{
			name: "mixed currency within a quote",
			raw: []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[
				{"sku":"A","quantity":1,"unit_price_decimal":"10.00","currency":"USD"},
				{"sku":"B","quantity":1,"unit_price_decimal":"10.00","currency":"EUR"}
			]}]}`),
		},
		{
			name: "int64 overflow in total",
			raw: []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[
				{"sku":"A","quantity":2,"unit_price_decimal":"92233720368547758.07","currency":"USD"}
			]}]}`),
		},
		{
			name: "empty quotes array",
			raw:  []byte(`{"quotes":[]}`),
		},
		{
			name: "duplicate quote_id in batch",
			raw: []byte(`{"quotes":[
				{"quote_id":"q1","tenant_id":"t1","items":[{"sku":"A","quantity":1,"unit_price_decimal":"1.00","currency":"USD"}]},
				{"quote_id":" q1 ","tenant_id":"t2","items":[{"sku":"B","quantity":1,"unit_price_decimal":"2.00","currency":"USD"}]}
			]}`),
		},
		{
			name: "blank tenant_id",
			raw:  []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"  ","items":[{"sku":"A","quantity":1,"unit_price_decimal":"1.00","currency":"USD"}]}]}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseBatchQuotes(tc.raw); err == nil {
				t.Fatalf("ParseBatchQuotes() succeeded with %+v, expected fail-closed error", got)
			}
		})
	}

	// Verify specific sentinel wrapping on mixed currency & overflow.
	mixed := []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[
		{"sku":"A","quantity":1,"unit_price_decimal":"10.00","currency":"USD"},
		{"sku":"B","quantity":1,"unit_price_decimal":"10.00","currency":"GBP"}
	]}]}`)
	if _, err := ParseBatchQuotes(mixed); !errors.Is(err, ErrMixedCurrency) {
		t.Fatalf("mixed currency err = %v, want ErrMixedCurrency", err)
	}

	overflow := []byte(`{"quotes":[{"quote_id":"q1","tenant_id":"t1","items":[
		{"sku":"A","quantity":2,"unit_price_decimal":"92233720368547758.07","currency":"USD"}
	]}]}`)
	if _, err := ParseBatchQuotes(overflow); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("overflow err = %v, want ErrMoneyOverflow", err)
	}
}
