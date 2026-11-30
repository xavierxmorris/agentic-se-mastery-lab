package a07evolution

import (
	"errors"
	"testing"
)

func TestLearner_MultiHopUpcastChainingAndDowngradeGuard(t *testing.T) {
	reg := DefaultOrderRegistry()

	v1 := EventEnvelope{
		EventType:     "order.created",
		SchemaVersion: 1,
		Payload: map[string]any{
			"order_id":       "ord-chain-1",
			"amount_dollars": "42.50",
		},
	}

	// Must chain v1 -> v2 -> v3 in a single UpcastTo call.
	v3, err := reg.UpcastTo(v1, 3)
	if err != nil {
		t.Fatalf("UpcastTo(v1, 3) failed: %v", err)
	}
	if v3.SchemaVersion != 3 {
		t.Fatalf("expected chained schema version 3, got %d", v3.SchemaVersion)
	}
	money, ok := v3.Payload["money"].(map[string]any)
	if !ok {
		t.Fatalf("expected v3 money map, got %#v", v3.Payload)
	}
	if money["cents"] != int64(4250) || money["currency"] != "USD" {
		t.Fatalf("unexpected v3 money: %#v", money)
	}
	if v3.Payload["shipping_tier"] != "standard" || v3.Payload["tenant_id"] != "default" {
		t.Fatalf("unexpected defaults: %#v", v3.Payload)
	}
	// Original v1 payload must remain untouched.
	if v1.Payload["amount_dollars"] != "42.50" {
		t.Fatal("UpcastTo mutated caller input payload")
	}

	// Never silently downgrade v3 -> v2.
	if _, err := reg.UpcastTo(v3, 2); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("expected ErrUnsupportedVersion on downgrade, got %v", err)
	}
}

func TestLearner_ParseDecimalToCentsExactIntegerMath(t *testing.T) {
	// Classic IEEE-754 float64*100 truncation traps.
	cases := []struct {
		raw  string
		want int64
	}{
		{"0.29", 29},
		{"2.30", 230},
		{"4.10", 410},
		{"18.95", 1895},
		{"19.99", 1999},
		{"19.5", 1950},
		{"100", 10000},
	}
	for _, tc := range cases {
		got, err := ParseDecimalToCents(tc.raw)
		if err != nil {
			t.Fatalf("ParseDecimalToCents(%q) error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ParseDecimalToCents(%q) = %d, want %d (possible float64 drift)", tc.raw, got, tc.want)
		}
	}

	// Reject >2 fractional digits, negatives, and blank strings.
	for _, bad := range []string{"1.234", "-0.50", "", "12.", ".99", "abc"} {
		if _, err := ParseDecimalToCents(bad); !errors.Is(err, ErrInvalidDecimal) {
			t.Fatalf("ParseDecimalToCents(%q) got %v, want ErrInvalidDecimal", bad, err)
		}
	}
}

func TestLearner_UpcasterPreservesUnknownForwardCompatFields(t *testing.T) {
	reg := DefaultOrderRegistry()

	v1 := EventEnvelope{
		EventType:     "order.created",
		SchemaVersion: 1,
		Payload: map[string]any{
			"order_id":         "ord-ext-1",
			"amount_dollars":   "19.95",
			"loyalty_campaign": "black-friday-vip",
			"trace_hint":       "canary-east",
			"promo_meta":       map[string]any{"coupon": "SAVE10"},
		},
	}

	v2, err := reg.UpcastTo(v1, 2)
	if err != nil {
		t.Fatalf("v1 -> v2 failed: %v", err)
	}
	if v2.Payload["loyalty_campaign"] != "black-friday-vip" || v2.Payload["trace_hint"] != "canary-east" {
		t.Fatalf("v1 -> v2 dropped unknown extension keys: %#v", v2.Payload)
	}

	v3, err := reg.UpcastTo(v1, 3)
	if err != nil {
		t.Fatalf("v1 -> v3 failed: %v", err)
	}
	if v3.Payload["loyalty_campaign"] != "black-friday-vip" || v3.Payload["trace_hint"] != "canary-east" {
		t.Fatalf("v1 -> v3 dropped unknown extension keys: %#v", v3.Payload)
	}
	promo, ok := v3.Payload["promo_meta"].(map[string]any)
	if !ok || promo["coupon"] != "SAVE10" {
		t.Fatalf("v1 -> v3 dropped nested unknown promo_meta: %#v", v3.Payload["promo_meta"])
	}
}

func TestLearner_ExpandContractDualReadFallbackAndDualWrite(t *testing.T) {
	var adapter ExpandContractAdapter

	// Legacy record with only "customer" must still resolve via fallback.
	legacyID, err := adapter.DualReadCustomerID(map[string]any{
		"order_id": "ord-legacy-1",
		"customer": "cust-legacy-42",
	})
	if err != nil || legacyID != "cust-legacy-42" {
		t.Fatalf("DualReadCustomerID legacy fallback = (%q, %v), want (cust-legacy-42, nil)", legacyID, err)
	}

	// New field takes precedence when both are present.
	newID, err := adapter.DualReadCustomerID(map[string]any{
		"customer_id": "cust-v2-99",
		"customer":    "cust-legacy-42",
	})
	if err != nil || newID != "cust-v2-99" {
		t.Fatalf("DualReadCustomerID prefer new = (%q, %v), want (cust-v2-99, nil)", newID, err)
	}

	// DualWrite populates both fields without mutating the caller map.
	orig := map[string]any{"order_id": "ord-expand-1"}
	expanded := adapter.DualWriteCustomerID(orig, "cust-dual-7")
	if expanded["customer_id"] != "cust-dual-7" || expanded["customer"] != "cust-dual-7" {
		t.Fatalf("DualWriteCustomerID missing dual keys: %#v", expanded)
	}
	if _, mutated := orig["customer_id"]; mutated {
		t.Fatal("DualWriteCustomerID mutated caller map")
	}
}
