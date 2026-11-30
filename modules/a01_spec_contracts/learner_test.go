package a01spec

import "testing"

// Write at least 4 adversarial tests targeting Drill A's contracts and edge cases:
//   - Strict unknown-member, duplicate-key, and invalid-UTF-8 rejection
//   - Mixed-currency rejection across Money.Add and OrderCommand lines
//   - Deterministic tag normalization (sorting + deduplication) and canonical Fingerprint stability
//   - Signed int64 overflow protection in Money.Add, Money.Mul, and OrderCommand.Total
//
// Your tests must pass on your implementation AND kill all 4 seeded mutants in seeded_bugs/.

func TestLearnerPlaceholder_ParseOrderCommand(t *testing.T) {
	raw := []byte(`{
		"order_id": "ord-001",
		"tenant_id": "Acme",
		"lines": [
			{"sku": "WIDGET-1", "quantity": 2, "unit_price_cents": 1250, "currency": "usd"}
		],
		"tags": ["rush"]
	}`)

	cmd, err := ParseOrderCommand(raw)
	if err != nil {
		t.Fatalf("ParseOrderCommand() unexpected error: %v", err)
	}
	if cmd.OrderID != "ord-001" {
		t.Fatalf("OrderID = %q, want %q", cmd.OrderID, "ord-001")
	}
}
