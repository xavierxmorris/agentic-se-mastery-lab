package a02harness

import "testing"

// Write at least 4 adversarial Test* functions PLUS a native Go Fuzz* function
// (func FuzzDecodeFrame(f *testing.F)) targeting Drill A's invariants:
//   - Penny conservation (sum(alloc) == discountCents) with largest-remainder distribution
//   - Deterministic lowest-index tie-breaking on equal remainders
//   - CRC32 single-bit corruption detection in DecodeFrame
//   - MaxFramePayloadBytes enforcement in EncodeFrame and DecodeFrame
//   - Native Go fuzzing of DecodeFrame with zero panics and round-trip consistency
//
// Your tests must pass on your implementation AND kill all 4 seeded mutants in seeded_bugs/.

func TestLearnerPlaceholder_AllocateDiscount(t *testing.T) {
	lines := []LineItem{
		{SKU: "A", SubtotalCents: 100},
		{SKU: "B", SubtotalCents: 100},
	}
	alloc, err := AllocateDiscount(lines, 50)
	if err != nil {
		t.Fatalf("AllocateDiscount unexpected error: %v", err)
	}
	if len(alloc) != 2 || alloc[0] != 25 || alloc[1] != 25 {
		t.Fatalf("alloc = %v, want [25 25]", alloc)
	}
}
