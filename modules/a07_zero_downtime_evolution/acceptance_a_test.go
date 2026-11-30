package a07evolution

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func TestAcceptanceA_ParseDecimalToCents(t *testing.T) {
	valid := []struct {
		in   string
		want int64
	}{
		{"0", 0},
		{"0.0", 0},
		{"0.00", 0},
		{"0.01", 1},
		{"0.29", 29},
		{"2.30", 230},
		{"4.10", 410},
		{"18.95", 1895},
		{"19.5", 1950},
		{"19.95", 1995},
		{"19.99", 1999},
		{"100", 10000},
		{"100.10", 10010},
		{"92233720368547758.07", math.MaxInt64},
	}
	for _, tc := range valid {
		got, err := ParseDecimalToCents(tc.in)
		if err != nil {
			t.Errorf("ParseDecimalToCents(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseDecimalToCents(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"-1.00",
		"-0.01",
		"+10.00",
		"1.234",
		"0.001",
		"12.",
		".50",
		".",
		"1.2.3",
		"19.9a",
		"$19.95",
		"1,000.00",
		"19.95 ",
		" 19.95",
		"92233720368547758.08",
		"99999999999999999999.00",
	}
	for _, in := range invalid {
		got, err := ParseDecimalToCents(in)
		if !errors.Is(err, ErrInvalidDecimal) {
			t.Errorf("ParseDecimalToCents(%q) = (%d, %v), want ErrInvalidDecimal", in, got, err)
		}
	}
}

func TestAcceptanceA_UpcasterRegistryContracts(t *testing.T) {
	reg := NewUpcasterRegistry()

	// Reject invalid registrations.
	if err := reg.Register("", 1, 2, func(e EventEnvelope) (EventEnvelope, error) { return e, nil }); !errors.Is(err, ErrMissingField) {
		t.Fatalf("empty eventType: got %v, want ErrMissingField", err)
	}
	if err := reg.Register("order.created", 1, 2, nil); !errors.Is(err, ErrMissingField) {
		t.Fatalf("nil upcaster: got %v, want ErrMissingField", err)
	}
	if err := reg.Register("order.created", 2, 2, func(e EventEnvelope) (EventEnvelope, error) { return e, nil }); !errors.Is(err, ErrUpcastCycle) {
		t.Fatalf("self-loop hop: got %v, want ErrUpcastCycle", err)
	}
	if err := reg.Register("order.created", 3, 2, func(e EventEnvelope) (EventEnvelope, error) { return e, nil }); !errors.Is(err, ErrUpcastCycle) {
		t.Fatalf("backward hop: got %v, want ErrUpcastCycle", err)
	}

	// Register valid chain v1 -> v2 -> v3.
	if err := reg.Register("custom.ev", 1, 2, func(e EventEnvelope) (EventEnvelope, error) {
		e.Payload["step1"] = true
		e.SchemaVersion = 2
		return e, nil
	}); err != nil {
		t.Fatalf("register v1->v2: %v", err)
	}
	// Duplicate edge must be rejected.
	if err := reg.Register("custom.ev", 1, 2, func(e EventEnvelope) (EventEnvelope, error) { return e, nil }); !errors.Is(err, ErrUpcastCycle) {
		t.Fatalf("duplicate edge: got %v, want ErrUpcastCycle", err)
	}
	if err := reg.Register("custom.ev", 2, 3, func(e EventEnvelope) (EventEnvelope, error) {
		e.Payload["step2"] = true
		e.SchemaVersion = 3
		return e, nil
	}); err != nil {
		t.Fatalf("register v2->v3: %v", err)
	}

	// Same-version upcast returns deep clone without mutating original.
	orig := EventEnvelope{
		EventType:     "custom.ev",
		SchemaVersion: 2,
		Payload: map[string]any{
			"nested": map[string]any{"k": "v"},
		},
	}
	same, err := reg.UpcastTo(orig, 2)
	if err != nil {
		t.Fatalf("same-version upcast: %v", err)
	}
	same.Payload["nested"].(map[string]any)["k"] = "mutated"
	if orig.Payload["nested"].(map[string]any)["k"] != "v" {
		t.Fatal("same-version UpcastTo leaked shared map reference to caller input")
	}

	// Downgrade must be rejected.
	if _, err := reg.UpcastTo(EventEnvelope{EventType: "custom.ev", SchemaVersion: 3, Payload: map[string]any{}}, 2); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("downgrade v3->v2: got %v, want ErrUnsupportedVersion", err)
	}

	// Gap in chain must return ErrUnsupportedVersion.
	if _, err := reg.UpcastTo(EventEnvelope{EventType: "custom.ev", SchemaVersion: 1, Payload: map[string]any{}}, 4); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("missing hop to v4: got %v, want ErrUnsupportedVersion", err)
	}

	// Non-advancing custom upcaster triggers cycle guard.
	badReg := NewUpcasterRegistry()
	if err := badReg.Register("bad.ev", 1, 2, func(e EventEnvelope) (EventEnvelope, error) {
		// Deliberately fails to bump SchemaVersion.
		return e, nil
	}); err != nil {
		t.Fatalf("register bad.ev: %v", err)
	}
	if _, err := badReg.UpcastTo(EventEnvelope{EventType: "bad.ev", SchemaVersion: 1, Payload: map[string]any{}}, 2); !errors.Is(err, ErrUpcastCycle) {
		t.Fatalf("non-advancing upcaster: got %v, want ErrUpcastCycle", err)
	}
}

func TestAcceptanceA_DefaultOrderRegistryUpcastAndUnknownKeys(t *testing.T) {
	reg := DefaultOrderRegistry()

	v1Input := EventEnvelope{
		EventType:     "order.created",
		SchemaVersion: 1,
		Payload: map[string]any{
			"order_id":         "ord-1001",
			"amount_dollars":   "19.99",
			"loyalty_campaign": "vip-2026",
			"promo_meta":       map[string]any{"channel": "mobile"},
		},
	}

	// Upgrade v1 -> v2.
	v2, err := reg.UpcastTo(v1Input, 2)
	if err != nil {
		t.Fatalf("v1 -> v2 failed: %v", err)
	}
	if v2.SchemaVersion != 2 {
		t.Fatalf("v2.SchemaVersion = %d, want 2", v2.SchemaVersion)
	}
	if got, ok := v2.Payload["amount_cents"].(int64); !ok || got != 1999 {
		t.Fatalf("v2 amount_cents = %#v, want int64(1999)", v2.Payload["amount_cents"])
	}
	if _, exists := v2.Payload["amount_dollars"]; exists {
		t.Fatal("v2 payload must remove legacy amount_dollars")
	}
	if v2.Payload["currency"] != "USD" || v2.Payload["tenant_id"] != "default" {
		t.Fatalf("v2 defaults wrong: currency=%v tenant_id=%v", v2.Payload["currency"], v2.Payload["tenant_id"])
	}
	if v2.Payload["loyalty_campaign"] != "vip-2026" {
		t.Fatalf("v2 dropped unknown key loyalty_campaign: %#v", v2.Payload)
	}

	// Caller input must remain untouched.
	if v1Input.Payload["amount_dollars"] != "19.99" {
		t.Fatal("UpcastTo mutated caller v1Input payload")
	}
	if _, mutated := v1Input.Payload["amount_cents"]; mutated {
		t.Fatal("UpcastTo injected amount_cents into caller v1Input payload")
	}

	// Multi-hop upgrade v1 -> v3.
	v3, err := reg.UpcastTo(v1Input, 3)
	if err != nil {
		t.Fatalf("v1 -> v3 failed: %v", err)
	}
	if v3.SchemaVersion != 3 {
		t.Fatalf("v3.SchemaVersion = %d, want 3", v3.SchemaVersion)
	}
	money, ok := v3.Payload["money"].(map[string]any)
	if !ok {
		t.Fatalf("v3 money missing or wrong type: %#v", v3.Payload["money"])
	}
	if money["cents"] != int64(1999) || money["currency"] != "USD" {
		t.Fatalf("v3 money = %#v, want cents=1999 currency=USD", money)
	}
	if _, exists := v3.Payload["amount_cents"]; exists {
		t.Fatal("v3 must remove amount_cents")
	}
	if _, exists := v3.Payload["currency"]; exists {
		t.Fatal("v3 must remove top-level currency")
	}
	if v3.Payload["shipping_tier"] != "standard" {
		t.Fatalf("v3 shipping_tier = %v, want standard", v3.Payload["shipping_tier"])
	}
	if v3.Payload["tenant_id"] != "default" {
		t.Fatalf("v3 tenant_id = %v, want default", v3.Payload["tenant_id"])
	}
	if v3.Payload["loyalty_campaign"] != "vip-2026" {
		t.Fatalf("v3 dropped unknown key loyalty_campaign: %#v", v3.Payload)
	}
	if !reflect.DeepEqual(v3.Payload["promo_meta"], map[string]any{"channel": "mobile"}) {
		t.Fatalf("v3 dropped or altered nested unknown promo_meta: %#v", v3.Payload["promo_meta"])
	}

	// Existing explicit currency/tenant_id/shipping_tier must not be overwritten.
	v1Custom := EventEnvelope{
		EventType:     "order.created",
		SchemaVersion: 1,
		Payload: map[string]any{
			"order_id":       "ord-1002",
			"amount_dollars": "0.29",
			"currency":       "EUR",
			"tenant_id":      "eu-west",
			"shipping_tier":  "express",
		},
	}
	v3Custom, err := reg.UpcastTo(v1Custom, 3)
	if err != nil {
		t.Fatalf("custom v1 -> v3 failed: %v", err)
	}
	moneyCustom := v3Custom.Payload["money"].(map[string]any)
	if moneyCustom["cents"] != int64(29) || moneyCustom["currency"] != "EUR" {
		t.Fatalf("custom money = %#v, want cents=29 currency=EUR", moneyCustom)
	}
	if v3Custom.Payload["tenant_id"] != "eu-west" || v3Custom.Payload["shipping_tier"] != "express" {
		t.Fatalf("custom fields overwritten: tenant=%v shipping=%v", v3Custom.Payload["tenant_id"], v3Custom.Payload["shipping_tier"])
	}
}

func TestAcceptanceA_ExpandContractAdapter(t *testing.T) {
	var adapter ExpandContractAdapter

	// Prefer customer_id over legacy customer.
	id, err := adapter.DualReadCustomerID(map[string]any{
		"customer_id": "cust-new",
		"customer":    "cust-old",
	})
	if err != nil || id != "cust-new" {
		t.Fatalf("DualReadCustomerID prefer new: got (%q, %v), want (cust-new, nil)", id, err)
	}

	// Fallback to legacy customer when customer_id is absent.
	id, err = adapter.DualReadCustomerID(map[string]any{
		"customer": "cust-legacy",
	})
	if err != nil || id != "cust-legacy" {
		t.Fatalf("DualReadCustomerID fallback legacy: got (%q, %v), want (cust-legacy, nil)", id, err)
	}

	// Missing both returns ErrMissingField.
	if _, err := adapter.DualReadCustomerID(map[string]any{"order_id": "ord-1"}); !errors.Is(err, ErrMissingField) {
		t.Fatalf("DualReadCustomerID missing: got %v, want ErrMissingField", err)
	}
	if _, err := adapter.DualReadCustomerID(nil); !errors.Is(err, ErrMissingField) {
		t.Fatalf("DualReadCustomerID nil: got %v, want ErrMissingField", err)
	}

	// DualWriteCustomerID writes both keys without mutating caller map.
	src := map[string]any{
		"order_id": "ord-9",
		"meta":     map[string]any{"region": "au"},
	}
	written := adapter.DualWriteCustomerID(src, "cust-777")
	if written["customer_id"] != "cust-777" || written["customer"] != "cust-777" || written["order_id"] != "ord-9" {
		t.Fatalf("DualWriteCustomerID unexpected map: %#v", written)
	}
	if _, leaked := src["customer_id"]; leaked {
		t.Fatal("DualWriteCustomerID mutated caller map")
	}
	written["meta"].(map[string]any)["region"] = "mutated"
	if src["meta"].(map[string]any)["region"] != "au" {
		t.Fatal("DualWriteCustomerID leaked nested map reference")
	}
}
