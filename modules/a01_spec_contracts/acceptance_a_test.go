package a01spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"testing"
)

func TestAcceptanceA_MoneyValueTypeAndOverflow(t *testing.T) {
	m, err := NewMoney(1250, " usd ")
	if err != nil {
		t.Fatalf("NewMoney valid input failed: %v", err)
	}
	if m.Cents() != 1250 || m.Currency() != "USD" {
		t.Fatalf("NewMoney = (%d, %q), want (1250, USD)", m.Cents(), m.Currency())
	}

	if _, err := NewMoney(0, "eur"); err != nil {
		t.Fatalf("NewMoney zero cents should be valid: %v", err)
	}

	if _, err := NewMoney(-1, "USD"); err == nil {
		t.Fatal("NewMoney(-1, USD) expected error, got nil")
	}

	for _, badCur := range []string{"", "US", "USDA", "12A", "U$D", "ÄBC", "   "} {
		if _, err := NewMoney(100, badCur); !errors.Is(err, ErrInvalidCurrency) {
			t.Fatalf("NewMoney(100, %q) err = %v, want ErrInvalidCurrency", badCur, err)
		}
	}

	usdA, _ := NewMoney(500, "USD")
	usdB, _ := NewMoney(750, "USD")
	eur, _ := NewMoney(500, "EUR")

	sum, err := usdA.Add(usdB)
	if err != nil || sum.Cents() != 1250 || sum.Currency() != "USD" {
		t.Fatalf("Add valid = (%v, %v), want (1250 USD, nil)", sum, err)
	}

	if _, err := usdA.Add(eur); !errors.Is(err, ErrMixedCurrency) {
		t.Fatalf("Add mixed currency err = %v, want ErrMixedCurrency", err)
	}

	maxUSD, _ := NewMoney(math.MaxInt64, "USD")
	oneUSD, _ := NewMoney(1, "USD")
	if _, err := maxUSD.Add(oneUSD); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("Add overflow err = %v, want ErrMoneyOverflow", err)
	}

	if _, err := usdA.Mul(0); !errors.Is(err, ErrInvalidQuantity) {
		t.Fatalf("Mul(0) err = %v, want ErrInvalidQuantity", err)
	}
	if _, err := usdA.Mul(-3); !errors.Is(err, ErrInvalidQuantity) {
		t.Fatalf("Mul(-3) err = %v, want ErrInvalidQuantity", err)
	}
	if _, err := maxUSD.Mul(2); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("Mul overflow err = %v, want ErrMoneyOverflow", err)
	}

	zeroUSD, _ := NewMoney(0, "USD")
	zMul, err := zeroUSD.Mul(math.MaxInt64)
	if err != nil || zMul.Cents() != 0 {
		t.Fatalf("zeroUSD.Mul(MaxInt64) = (%v, %v), want (0 USD, nil)", zMul, err)
	}

	if _, err := (Money{}).Add(usdA); !errors.Is(err, ErrInvalidCurrency) {
		t.Fatalf("zero Money.Add err = %v, want ErrInvalidCurrency", err)
	}
	if _, err := (Money{}).Mul(2); !errors.Is(err, ErrInvalidCurrency) {
		t.Fatalf("zero Money.Mul err = %v, want ErrInvalidCurrency", err)
	}
}

func TestAcceptanceA_ParseOrderCommandStrictValidation(t *testing.T) {
	validJSON := []byte(`{
		"order_id": "  ord-9001  ",
		"tenant_id": "  Acme-Corp  ",
		"lines": [
			{"sku": " SKU-A ", "quantity": 2, "unit_price_cents": 1250, "currency": " usd "},
			{"sku": "SKU-B", "quantity": 3, "unit_price_cents": 500, "currency": "USD"}
		],
		"tags": [" vip ", "rush", "vip", "priority"]
	}`)

	cmd, err := ParseOrderCommand(validJSON)
	if err != nil {
		t.Fatalf("ParseOrderCommand valid failed: %v", err)
	}
	if cmd.OrderID != "ord-9001" {
		t.Fatalf("OrderID = %q, want %q", cmd.OrderID, "ord-9001")
	}
	if cmd.TenantID != "acme-corp" {
		t.Fatalf("TenantID = %q, want %q", cmd.TenantID, "acme-corp")
	}
	if len(cmd.Lines) != 2 || cmd.Lines[0].SKU != "SKU-A" {
		t.Fatalf("unexpected Lines: %+v", cmd.Lines)
	}
	wantTags := []string{"priority", "rush", "vip"}
	if !slices.Equal(cmd.Tags, wantTags) {
		t.Fatalf("Tags = %v, want %v", cmd.Tags, wantTags)
	}

	total, err := cmd.Total()
	if err != nil {
		t.Fatalf("Total() failed: %v", err)
	}
	if total.Cents() != 4000 || total.Currency() != "USD" {
		t.Fatalf("Total() = (%d, %q), want (4000, USD)", total.Cents(), total.Currency())
	}

	cases := []struct {
		name    string
		raw     []byte
		wantErr error
	}{
		{
			name:    "unknown top-level member",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}],"extra":true}`),
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "unknown line member",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD","discount":5}]}`),
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "duplicate object key",
			raw:     []byte(`{"order_id":"o1","order_id":"o2","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`),
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "case-mismatched key",
			raw:     []byte(`{"Order_ID":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`),
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "invalid UTF-8 bytes",
			raw:     []byte("{\"order_id\":\"o1\xff\",\"tenant_id\":\"t1\",\"lines\":[{\"sku\":\"A\",\"quantity\":1,\"unit_price_cents\":100,\"currency\":\"USD\"}]}"),
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "null top-level",
			raw:     []byte(`null`),
			wantErr: ErrInvalidJSON,
		},
		{
			name:    "blank order_id",
			raw:     []byte(`{"order_id":"   ","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`),
			wantErr: ErrBlankField,
		},
		{
			name:    "blank tenant_id",
			raw:     []byte(`{"order_id":"o1","tenant_id":"","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`),
			wantErr: ErrBlankField,
		},
		{
			name:    "blank sku",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"  ","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`),
			wantErr: ErrBlankField,
		},
		{
			name:    "empty lines",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[]}`),
			wantErr: ErrEmptyLines,
		},
		{
			name:    "zero quantity",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":0,"unit_price_cents":100,"currency":"USD"}]}`),
			wantErr: ErrInvalidQuantity,
		},
		{
			name:    "invalid currency",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"US"}]}`),
			wantErr: ErrInvalidCurrency,
		},
		{
			name:    "mixed currencies across lines",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"},{"sku":"B","quantity":1,"unit_price_cents":100,"currency":"EUR"}]}`),
			wantErr: ErrMixedCurrency,
		},
		{
			name:    "blank tag",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}],"tags":["vip","  "]}`),
			wantErr: ErrBlankTag,
		},
		{
			name:    "overflow in line multiplication",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":2,"unit_price_cents":9223372036854775807,"currency":"USD"}]}`),
			wantErr: ErrMoneyOverflow,
		},
		{
			name:    "overflow in multi-line sum",
			raw:     []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":9223372036854775807,"currency":"USD"},{"sku":"B","quantity":1,"unit_price_cents":1,"currency":"USD"}]}`),
			wantErr: ErrMoneyOverflow,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseOrderCommand(tc.raw); !errors.Is(err, tc.wantErr) {
				t.Fatalf("ParseOrderCommand() err = %v, want %v", err, tc.wantErr)
			}
		})
	}

	// Negative unit_price_cents must also fail.
	negRaw := []byte(`{"order_id":"o1","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":-50,"currency":"USD"}]}`)
	if _, err := ParseOrderCommand(negRaw); err == nil {
		t.Fatal("ParseOrderCommand with negative unit_price_cents expected error, got nil")
	}
}

func TestAcceptanceA_CanonicalJSONAndDeterministicFingerprint(t *testing.T) {
	rawA := []byte(`{
		"tags": ["rush", "vip", "rush"],
		"tenant_id": "  ACME  ",
		"order_id": " ord-42 ",
		"lines": [
			{"currency": "usd", "unit_price_cents": 1999, "quantity": 2, "sku": " WIDGET "}
		]
	}`)
	rawB := []byte(`{
		"order_id": "ord-42",
		"tenant_id": "acme",
		"lines": [
			{"sku": "WIDGET", "quantity": 2, "unit_price_cents": 1999, "currency": "USD"}
		],
		"tags": ["vip", "rush"]
	}`)

	cmdA, err := ParseOrderCommand(rawA)
	if err != nil {
		t.Fatalf("ParseOrderCommand(rawA) failed: %v", err)
	}
	cmdB, err := ParseOrderCommand(rawB)
	if err != nil {
		t.Fatalf("ParseOrderCommand(rawB) failed: %v", err)
	}

	canonA, err := cmdA.CanonicalJSON()
	if err != nil {
		t.Fatalf("cmdA.CanonicalJSON() failed: %v", err)
	}
	canonB, err := cmdB.CanonicalJSON()
	if err != nil {
		t.Fatalf("cmdB.CanonicalJSON() failed: %v", err)
	}
	if !bytes.Equal(canonA, canonB) {
		t.Fatalf("canonical JSON diverged:\nA: %s\nB: %s", canonA, canonB)
	}

	fpA, err := cmdA.Fingerprint()
	if err != nil {
		t.Fatalf("cmdA.Fingerprint() failed: %v", err)
	}
	fpB, err := cmdB.Fingerprint()
	if err != nil {
		t.Fatalf("cmdB.Fingerprint() failed: %v", err)
	}
	if fpA != fpB {
		t.Fatalf("Fingerprint diverged: %q vs %q", fpA, fpB)
	}

	wantDigest := sha256.Sum256(canonA)
	wantHex := hex.EncodeToString(wantDigest[:])
	if fpA != wantHex {
		t.Fatalf("Fingerprint = %q, want sha256(CanonicalJSON) = %q", fpA, wantHex)
	}

	// Round-trip: CanonicalJSON must parse cleanly and yield the exact same fingerprint.
	roundTrip, err := ParseOrderCommand(canonA)
	if err != nil {
		t.Fatalf("round-trip ParseOrderCommand(canonA) failed: %v", err)
	}
	fpRT, err := roundTrip.Fingerprint()
	if err != nil {
		t.Fatalf("roundTrip.Fingerprint() failed: %v", err)
	}
	if fpRT != fpA {
		t.Fatalf("round-trip fingerprint = %q, want %q", fpRT, fpA)
	}
}
