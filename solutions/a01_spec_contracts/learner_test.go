package a01spec

import (
	"errors"
	"math"
	"slices"
	"testing"
)

func TestParseOrderCommand_RejectsUnknownFields(t *testing.T) {
	raw := []byte(`{
		"order_id": "ord-100",
		"tenant_id": "acme",
		"lines": [
			{"sku": "SKU-1", "quantity": 1, "unit_price_cents": 500, "currency": "USD"}
		],
		"unexpected_override": true
	}`)
	if _, err := ParseOrderCommand(raw); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("ParseOrderCommand with unknown top-level field: err = %v, want ErrInvalidJSON", err)
	}

	nestedUnknown := []byte(`{
		"order_id": "ord-100",
		"tenant_id": "acme",
		"lines": [
			{"sku": "SKU-1", "quantity": 1, "unit_price_cents": 500, "currency": "USD", "shadow_price": 0}
		]
	}`)
	if _, err := ParseOrderCommand(nestedUnknown); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("ParseOrderCommand with unknown nested field: err = %v, want ErrInvalidJSON", err)
	}
}

func TestOrderCommand_RejectsMixedCurrency(t *testing.T) {
	usd, err := NewMoney(1000, "USD")
	if err != nil {
		t.Fatalf("NewMoney(USD) failed: %v", err)
	}
	eur, err := NewMoney(500, "EUR")
	if err != nil {
		t.Fatalf("NewMoney(EUR) failed: %v", err)
	}
	if _, err := usd.Add(eur); !errors.Is(err, ErrMixedCurrency) {
		t.Fatalf("usd.Add(eur) err = %v, want ErrMixedCurrency", err)
	}

	rawMixed := []byte(`{
		"order_id": "ord-mixed",
		"tenant_id": "acme",
		"lines": [
			{"sku": "A", "quantity": 1, "unit_price_cents": 1000, "currency": "USD"},
			{"sku": "B", "quantity": 2, "unit_price_cents": 500, "currency": "EUR"}
		]
	}`)
	if _, err := ParseOrderCommand(rawMixed); !errors.Is(err, ErrMixedCurrency) {
		t.Fatalf("ParseOrderCommand mixed currency err = %v, want ErrMixedCurrency", err)
	}
}

func TestOrderCommand_CanonicalTagsDeduplicationAndFingerprint(t *testing.T) {
	withDupTags := []byte(`{
		"order_id": " ord-77 ",
		"tenant_id": " ACME ",
		"lines": [
			{"sku": " ITEM-1 ", "quantity": 2, "unit_price_cents": 1250, "currency": "usd"}
		],
		"tags": ["vip", "rush", " vip ", "rush"]
	}`)
	canonicalInput := []byte(`{
		"order_id": "ord-77",
		"tenant_id": "acme",
		"lines": [
			{"sku": "ITEM-1", "quantity": 2, "unit_price_cents": 1250, "currency": "USD"}
		],
		"tags": ["rush", "vip"]
	}`)

	cmdDup, err := ParseOrderCommand(withDupTags)
	if err != nil {
		t.Fatalf("ParseOrderCommand(withDupTags) failed: %v", err)
	}
	wantTags := []string{"rush", "vip"}
	if !slices.Equal(cmdDup.Tags, wantTags) {
		t.Fatalf("Tags = %v, want deduplicated %v", cmdDup.Tags, wantTags)
	}

	cmdCanon, err := ParseOrderCommand(canonicalInput)
	if err != nil {
		t.Fatalf("ParseOrderCommand(canonicalInput) failed: %v", err)
	}

	fpDup, err := cmdDup.Fingerprint()
	if err != nil {
		t.Fatalf("cmdDup.Fingerprint() failed: %v", err)
	}
	fpCanon, err := cmdCanon.Fingerprint()
	if err != nil {
		t.Fatalf("cmdCanon.Fingerprint() failed: %v", err)
	}
	if fpDup != fpCanon {
		t.Fatalf("Fingerprint mismatch for duplicate tags: %q vs %q", fpDup, fpCanon)
	}
}

func TestMoneyAndOrder_OverflowProtection(t *testing.T) {
	maxUSD, err := NewMoney(math.MaxInt64, "USD")
	if err != nil {
		t.Fatalf("NewMoney(MaxInt64) failed: %v", err)
	}
	oneUSD, _ := NewMoney(1, "USD")

	if _, err := maxUSD.Add(oneUSD); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("MaxInt64.Add(1) err = %v, want ErrMoneyOverflow", err)
	}
	if _, err := maxUSD.Mul(2); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("MaxInt64.Mul(2) err = %v, want ErrMoneyOverflow", err)
	}

	overflowOrder := []byte(`{
		"order_id": "ord-overflow",
		"tenant_id": "acme",
		"lines": [
			{"sku": "A", "quantity": 2, "unit_price_cents": 5000000000000000000, "currency": "USD"}
		]
	}`)
	if _, err := ParseOrderCommand(overflowOrder); !errors.Is(err, ErrMoneyOverflow) {
		t.Fatalf("ParseOrderCommand overflow err = %v, want ErrMoneyOverflow", err)
	}
}

func TestParseOrderCommand_StrictJSONv2AndRoundTrip(t *testing.T) {
	dupKey := []byte(`{"order_id":"a","order_id":"b","tenant_id":"t1","lines":[{"sku":"A","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`)
	if _, err := ParseOrderCommand(dupKey); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("duplicate key err = %v, want ErrInvalidJSON", err)
	}

	badUTF8 := []byte("{\"order_id\":\"a\xff\",\"tenant_id\":\"t1\",\"lines\":[{\"sku\":\"A\",\"quantity\":1,\"unit_price_cents\":100,\"currency\":\"USD\"}]}")
	if _, err := ParseOrderCommand(badUTF8); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("invalid UTF-8 err = %v, want ErrInvalidJSON", err)
	}

	good := []byte(`{"order_id":"ord-1","tenant_id":"TenantOne","lines":[{"sku":"S1","quantity":3,"unit_price_cents":499,"currency":"gbp"}],"tags":["b","a"]}`)
	cmd, err := ParseOrderCommand(good)
	if err != nil {
		t.Fatalf("ParseOrderCommand valid failed: %v", err)
	}
	canon, err := cmd.CanonicalJSON()
	if err != nil {
		t.Fatalf("CanonicalJSON failed: %v", err)
	}
	reloaded, err := ParseOrderCommand(canon)
	if err != nil {
		t.Fatalf("round-trip ParseOrderCommand failed: %v", err)
	}
	fp1, _ := cmd.Fingerprint()
	fp2, _ := reloaded.Fingerprint()
	if fp1 != fp2 {
		t.Fatalf("round-trip fingerprint mismatch: %q != %q", fp1, fp2)
	}
}
