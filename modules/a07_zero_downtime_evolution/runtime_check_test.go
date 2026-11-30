package a07evolution

import (
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"math"
	"reflect"
	"testing"
)

func TestRuntime_GoldenCompatibilityMatrixAndPrecision(t *testing.T) {
	// 50 precision-sensitive decimal vectors including notorious IEEE-754 traps.
	vectors := []struct {
		dollars string
		cents   int64
	}{
		{"0.00", 0},
		{"0.01", 1},
		{"0.07", 7},
		{"0.14", 14},
		{"0.28", 28},
		{"0.29", 29},
		{"0.55", 55},
		{"0.57", 57},
		{"0.58", 58},
		{"1.10", 110},
		{"1.15", 115},
		{"2.30", 230},
		{"4.10", 410},
		{"8.20", 820},
		{"9.99", 999},
		{"10.05", 1005},
		{"11.55", 1155},
		{"14.99", 1499},
		{"18.95", 1895},
		{"19.5", 1950},
		{"19.95", 1995},
		{"19.99", 1999},
		{"20.10", 2010},
		{"23.45", 2345},
		{"33.33", 3333},
		{"41.10", 4110},
		{"49.99", 4999},
		{"57.70", 5770},
		{"64.10", 6410},
		{"75.5", 7550},
		{"89.99", 8999},
		{"99.99", 9999},
		{"100", 10000},
		{"100.10", 10010},
		{"123.45", 12345},
		{"250.5", 25050},
		{"299.99", 29999},
		{"512.07", 51207},
		{"999.99", 99999},
		{"1000.01", 100001},
		{"1234.56", 123456},
		{"2048.29", 204829},
		{"4096.95", 409695},
		{"9999.99", 999999},
		{"12345.67", 1234567},
		{"50000", 5000000},
		{"99999.99", 9999999},
		{"123456.78", 12345678},
		{"999999.99", 99999999},
		{"92233720368547758.07", math.MaxInt64},
	}

	if len(vectors) != 50 {
		t.Fatalf("internal matrix check: expected 50 vectors, got %d", len(vectors))
	}

	reg := DefaultOrderRegistry()
	for i, tc := range vectors {
		gotCents, err := ParseDecimalToCents(tc.dollars)
		if err != nil {
			t.Fatalf("vector[%d] ParseDecimalToCents(%q): %v", i, tc.dollars, err)
		}
		if gotCents != tc.cents {
			t.Fatalf("vector[%d] ParseDecimalToCents(%q) = %d, want %d", i, tc.dollars, gotCents, tc.cents)
		}

		// Also verify full v1 -> v3 pipeline via MigrateEventsJSON with typed int64 decode.
		raw := fmt.Sprintf(`[{"event_type":"order.created","schema_version":1,"payload":{"order_id":"v-%02d","amount_dollars":%q,"trace_tag":"golden"}}]`, i, tc.dollars)
		migrated, err := MigrateEventsJSON([]byte(raw), 3)
		if err != nil {
			t.Fatalf("vector[%d] MigrateEventsJSON(%q): %v", i, tc.dollars, err)
		}

		type v3Envelope struct {
			EventType     string `json:"event_type"`
			SchemaVersion int    `json:"schema_version"`
			Payload       struct {
				OrderID      string `json:"order_id"`
				TenantID     string `json:"tenant_id"`
				ShippingTier string `json:"shipping_tier"`
				TraceTag     string `json:"trace_tag"`
				Money        struct {
					Cents    int64  `json:"cents"`
					Currency string `json:"currency"`
				} `json:"money"`
			} `json:"payload"`
		}
		var decoded []v3Envelope
		if err := json.Unmarshal(migrated, &decoded); err != nil {
			t.Fatalf("vector[%d] decode migrated JSON: %v", i, err)
		}
		if len(decoded) != 1 {
			t.Fatalf("vector[%d] expected 1 event, got %d", i, len(decoded))
		}
		if decoded[0].SchemaVersion != 3 || decoded[0].Payload.Money.Cents != tc.cents {
			t.Fatalf("vector[%d] (%q) migrated cents = %d (v%d), want %d (v3)",
				i, tc.dollars, decoded[0].Payload.Money.Cents, decoded[0].SchemaVersion, tc.cents)
		}
		if decoded[0].Payload.TraceTag != "golden" || decoded[0].Payload.TenantID != "default" || decoded[0].Payload.ShippingTier != "standard" {
			t.Fatalf("vector[%d] lost metadata/defaults: %+v", i, decoded[0].Payload)
		}
	}

	// Compatibility matrix across v1, v2, v3, and v3-with-future-v4-unknown-fields.
	matrix := []EventEnvelope{
		{
			EventType:     "order.created",
			SchemaVersion: 1,
			Payload: map[string]any{
				"order_id":        "m-v1",
				"amount_dollars":  "19.99",
				"ai_routing_hint": "fast-lane",
				"promo_meta":      map[string]any{"campaign": "bf2026", "stackable": true},
			},
		},
		{
			EventType:     "order.created",
			SchemaVersion: 2,
			Payload: map[string]any{
				"order_id":        "m-v2",
				"amount_cents":    int64(1999),
				"currency":        "USD",
				"tenant_id":       "default",
				"ai_routing_hint": "fast-lane",
				"promo_meta":      map[string]any{"campaign": "bf2026", "stackable": true},
			},
		},
		{
			EventType:     "order.created",
			SchemaVersion: 3,
			Payload: map[string]any{
				"order_id":        "m-v3",
				"money":           map[string]any{"cents": int64(1999), "currency": "USD"},
				"tenant_id":       "default",
				"shipping_tier":   "standard",
				"ai_routing_hint": "fast-lane",
				"promo_meta":      map[string]any{"campaign": "bf2026", "stackable": true},
			},
		},
	}

	for idx, env := range matrix {
		out, err := reg.UpcastTo(env, 3)
		if err != nil {
			t.Fatalf("matrix[%d] UpcastTo(v3): %v", idx, err)
		}
		if out.SchemaVersion != 3 {
			t.Fatalf("matrix[%d] SchemaVersion = %d, want 3", idx, out.SchemaVersion)
		}
		if out.Payload["ai_routing_hint"] != "fast-lane" {
			t.Fatalf("matrix[%d] dropped future field ai_routing_hint", idx)
		}
		if !reflect.DeepEqual(out.Payload["promo_meta"], map[string]any{"campaign": "bf2026", "stackable": true}) {
			t.Fatalf("matrix[%d] altered future nested field promo_meta: %#v", idx, out.Payload["promo_meta"])
		}
	}
}

func TestRuntime_ImmutabilityAndDeterministicCanonicalBytes(t *testing.T) {
	reg := DefaultOrderRegistry()

	input := EventEnvelope{
		EventType:     "order.created",
		SchemaVersion: 1,
		Payload: map[string]any{
			"order_id":        "ord-immutable",
			"amount_dollars":  "100.10",
			"ai_routing_hint": "canary-b",
			"promo_meta": map[string]any{
				"tags": []any{"vip", "zero-downtime"},
			},
		},
	}

	snapshot, err := json.Marshal(input, json.Deterministic(true))
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}

	upcasted, err := reg.UpcastTo(input, 3)
	if err != nil {
		t.Fatalf("UpcastTo(v3): %v", err)
	}
	// Mutate nested structures in returned envelope and ensure original input is untouched.
	upcasted.Payload["promo_meta"].(map[string]any)["tags"].([]any)[0] = "MUTATED"
	upcasted.Payload["extra_mut"] = "should-not-leak"

	after, err := json.Marshal(input, json.Deterministic(true))
	if err != nil {
		t.Fatalf("marshal after: %v", err)
	}
	if !bytes.Equal(snapshot, after) {
		t.Fatalf("caller input mutated!\nbefore: %s\nafter : %s", snapshot, after)
	}

	// Verify byte-for-byte deterministic canonical JSON serialization across 30 runs.
	raw := `[
		{"event_type":"order.created","schema_version":1,"payload":{"z_key":"z","a_key":"a","order_id":"det-1","amount_dollars":"18.95","promo_meta":{"k2":2,"k1":1},"ai_routing_hint":"v4-preview"}},
		{"event_type":"order.created","schema_version":2,"payload":{"order_id":"det-2","amount_cents":29,"currency":"USD","tenant_id":"t1","b_key":true,"a_key":false}}
	]`
	baseline, err := MigrateEventsJSON([]byte(raw), 3)
	if err != nil {
		t.Fatalf("MigrateEventsJSON baseline: %v", err)
	}
	for i := range 30 {
		got, err := MigrateEventsJSON([]byte(raw), 3)
		if err != nil {
			t.Fatalf("MigrateEventsJSON run %d: %v", i, err)
		}
		if !bytes.Equal(baseline, got) {
			t.Fatalf("non-deterministic bytes on run %d:\nwant: %s\ngot : %s", i, baseline, got)
		}
	}
}
