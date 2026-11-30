package a07evolution

import (
	"bytes"
	json "encoding/json/v2"
	"errors"
	"testing"
)

func TestAcceptanceB_MigrateEventsJSON_MultiVersionPrecisionAndUnknownFields(t *testing.T) {
	input := `[
		{
			"event_type": "order.created",
			"schema_version": 1,
			"payload": {
				"order_id": "ord-1",
				"amount_dollars": "19.99",
				"loyalty_campaign": "spring-vip",
				"trace_hint": "edge-ap-1"
			}
		},
		{
			"event_type": "order.created",
			"schema_version": 1,
			"payload": {
				"order_id": "ord-2",
				"amount_dollars": "0.29",
				"currency": "AUD"
			}
		},
		{
			"event_type": "order.created",
			"schema_version": 2,
			"payload": {
				"order_id": "ord-3",
				"amount_cents": 1895,
				"currency": "USD",
				"tenant_id": "tenant-z",
				"loyalty_campaign": "q4-retention"
			}
		},
		{
			"event_type": "order.created",
			"schema_version": 3,
			"payload": {
				"order_id": "ord-4",
				"money": {"cents": 410, "currency": "EUR"},
				"shipping_tier": "overnight",
				"tenant_id": "tenant-eu",
				"ai_routing_hint": "priority"
			}
		},
		{
			"event_type": "inventory.reserved",
			"schema_version": 1,
			"payload": {
				"sku": "SKU-42",
				"qty": 3
			}
		}
	]`

	outBytes, err := MigrateEventsJSON([]byte(input), 3)
	if err != nil {
		t.Fatalf("MigrateEventsJSON failed: %v", err)
	}

	var got []EventEnvelope
	if err := json.Unmarshal(outBytes, &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\nraw: %s", err, string(outBytes))
	}
	if len(got) != 5 {
		t.Fatalf("expected 5 migrated events, got %d", len(got))
	}

	// Event 0: v1 -> v3, exact 1999 cents, default tenant_id & shipping_tier, unknown fields preserved.
	e0 := got[0]
	if e0.SchemaVersion != 3 {
		t.Fatalf("event 0 schema_version = %d, want 3", e0.SchemaVersion)
	}
	m0, ok := e0.Payload["money"].(map[string]any)
	if !ok {
		t.Fatalf("event 0 missing money object: %#v", e0.Payload)
	}
	if m0["cents"] != float64(1999) || m0["currency"] != "USD" {
		t.Fatalf("event 0 money = %#v, want cents=1999 currency=USD", m0)
	}
	if e0.Payload["tenant_id"] != "default" {
		t.Fatalf("event 0 tenant_id = %v, want default", e0.Payload["tenant_id"])
	}
	if e0.Payload["shipping_tier"] != "standard" {
		t.Fatalf("event 0 shipping_tier = %v, want standard", e0.Payload["shipping_tier"])
	}
	if e0.Payload["loyalty_campaign"] != "spring-vip" || e0.Payload["trace_hint"] != "edge-ap-1" {
		t.Fatalf("event 0 dropped unknown fields: %#v", e0.Payload)
	}

	// Event 1: v1 -> v3, exact 29 cents (classic float bug 0.29*100 == 28.9999...), AUD preserved.
	e1 := got[1]
	if e1.SchemaVersion != 3 {
		t.Fatalf("event 1 schema_version = %d, want 3", e1.SchemaVersion)
	}
	m1 := e1.Payload["money"].(map[string]any)
	if m1["cents"] != float64(29) || m1["currency"] != "AUD" {
		t.Fatalf("event 1 money = %#v, want cents=29 currency=AUD", m1)
	}

	// Event 2: v2 -> v3, preserves tenant_id and unknown loyalty_campaign.
	e2 := got[2]
	if e2.SchemaVersion != 3 {
		t.Fatalf("event 2 schema_version = %d, want 3", e2.SchemaVersion)
	}
	m2 := e2.Payload["money"].(map[string]any)
	if m2["cents"] != float64(1895) || m2["currency"] != "USD" {
		t.Fatalf("event 2 money = %#v, want cents=1895 currency=USD", m2)
	}
	if e2.Payload["tenant_id"] != "tenant-z" || e2.Payload["loyalty_campaign"] != "q4-retention" {
		t.Fatalf("event 2 dropped fields: %#v", e2.Payload)
	}

	// Event 3: v3 -> v3 preserves future unknown field ai_routing_hint.
	e3 := got[3]
	if e3.SchemaVersion != 3 || e3.Payload["ai_routing_hint"] != "priority" || e3.Payload["shipping_tier"] != "overnight" {
		t.Fatalf("event 3 altered unexpectedly: %#v", e3)
	}

	// Event 4: non-order event untouched.
	e4 := got[4]
	if e4.EventType != "inventory.reserved" || e4.SchemaVersion != 1 || e4.Payload["sku"] != "SKU-42" {
		t.Fatalf("non-order event altered unexpectedly: %#v", e4)
	}
}

func TestAcceptanceB_MigrateEventsJSON_DeterministicAndErrorGuards(t *testing.T) {
	// Two semantically identical inputs with opposite key ordering must produce
	// byte-for-byte identical canonical JSON output.
	inputA := `[{"event_type":"order.created","schema_version":1,"payload":{"zeta":1,"alpha":2,"order_id":"ord-9","amount_dollars":"18.95","middle":"ok"}}]`
	inputB := `[{"payload":{"middle":"ok","amount_dollars":"18.95","order_id":"ord-9","alpha":2,"zeta":1},"schema_version":1,"event_type":"order.created"}]`

	first, err := MigrateEventsJSON([]byte(inputA), 3)
	if err != nil {
		t.Fatalf("MigrateEventsJSON(inputA): %v", err)
	}
	for i := range 20 {
		next, err := MigrateEventsJSON([]byte(inputB), 3)
		if err != nil {
			t.Fatalf("iteration %d failed: %v", i, err)
		}
		if !bytes.Equal(first, next) {
			t.Fatalf("non-deterministic output on iteration %d:\nfirst: %s\nnext : %s", i, first, next)
		}
	}

	// Reject downgrade attempts.
	v3JSON := `[{"event_type":"order.created","schema_version":3,"payload":{"order_id":"ord-x","money":{"cents":100,"currency":"USD"}}}]`
	if _, err := MigrateEventsJSON([]byte(v3JSON), 2); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("downgrade v3->v2: got %v, want ErrUnsupportedVersion", err)
	}

	// Reject invalid decimals.
	badDec := `[{"event_type":"order.created","schema_version":1,"payload":{"order_id":"ord-bad","amount_dollars":"19.999"}}]`
	if _, err := MigrateEventsJSON([]byte(badDec), 3); !errors.Is(err, ErrInvalidDecimal) {
		t.Fatalf("3-decimal input: got %v, want ErrInvalidDecimal", err)
	}

	// Reject malformed JSON.
	if _, err := MigrateEventsJSON([]byte(`not-json`), 3); err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}
