package a02harness

import (
	"encoding/json/v2"
	"slices"
	"testing"
)

func mustEncodeEventFrame(t *testing.T, kind uint8, seq uint64, ev LedgerEvent) []byte {
	t.Helper()
	payload, err := json.Marshal(ev, json.Deterministic(true))
	if err != nil {
		t.Fatalf("json.Marshal(LedgerEvent) failed: %v", err)
	}
	raw, err := EncodeFrame(Frame{Kind: kind, Seq: seq, Payload: payload})
	if err != nil {
		t.Fatalf("EncodeFrame failed: %v", err)
	}
	return raw
}

func TestAcceptanceB_DifferentialCompareIdenticalAndEmpty(t *testing.T) {
	diffEmpty, err := DifferentialCompare(nil, nil)
	if err != nil {
		t.Fatalf("DifferentialCompare(nil, nil) error: %v", err)
	}
	if !diffEmpty.Equal || len(diffEmpty.Mismatches) != 0 {
		t.Fatalf("empty diff = %+v, want Equal=true", diffEmpty)
	}

	f1 := mustEncodeEventFrame(t, 1, 10, LedgerEvent{ID: "ev-1", OrderID: "ord-1", AmountCents: 1500})
	f2 := mustEncodeEventFrame(t, 2, 11, LedgerEvent{ID: "ev-2", OrderID: "ord-1", AmountCents: -250})
	stream := append(slices.Clone(f1), f2...)

	diff, err := DifferentialCompare(stream, slices.Clone(stream))
	if err != nil {
		t.Fatalf("DifferentialCompare identical streams failed: %v", err)
	}
	if !diff.Equal || len(diff.Mismatches) != 0 {
		t.Fatalf("identical streams diff = %+v, want Equal=true", diff)
	}
}

func TestAcceptanceB_DifferentialCompareRejectsCorruptionAndTrailingGarbage(t *testing.T) {
	valid := mustEncodeEventFrame(t, 1, 1, LedgerEvent{ID: "ev-1", OrderID: "ord-1", AmountCents: 100})

	// Both streams identical garbage -> MUST error (anti-vacuous: never return Equal=true!).
	garbage := []byte("NOT-A-VALID-OP-FRAME-AT-ALL-12345")
	if diff, err := DifferentialCompare(garbage, garbage); err == nil {
		t.Fatalf("DifferentialCompare(garbage, garbage) returned nil error (diff=%+v); vacuous pass!", diff)
	}

	// Valid frame followed by 3 trailing garbage bytes (< 20B) -> MUST error!
	withTrailing := append(slices.Clone(valid), 0xDE, 0xAD, 0xBE)
	if diff, err := DifferentialCompare(valid, withTrailing); err == nil {
		t.Fatalf("DifferentialCompare with trailing garbage in candidate returned nil error (diff=%+v)", diff)
	}
	if diff, err := DifferentialCompare(withTrailing, valid); err == nil {
		t.Fatalf("DifferentialCompare with trailing garbage in reference returned nil error (diff=%+v)", diff)
	}

	// Valid frame followed by CRC-corrupted second frame -> MUST error!
	f2 := mustEncodeEventFrame(t, 1, 2, LedgerEvent{ID: "ev-2", OrderID: "ord-2", AmountCents: 200})
	corruptF2 := slices.Clone(f2)
	corruptF2[len(corruptF2)-1] ^= 0x80
	refStream := append(slices.Clone(valid), f2...)
	candCorrupt := append(slices.Clone(valid), corruptF2...)
	if diff, err := DifferentialCompare(refStream, candCorrupt); err == nil {
		t.Fatalf("DifferentialCompare with corrupt second frame returned nil error (diff=%+v)", diff)
	}
}

func TestAcceptanceB_DifferentialCompareDetectsKindPayloadAndIsDeterministic(t *testing.T) {
	// Same count and Seq, different Payload -> MUST report Equal=false.
	refA := mustEncodeEventFrame(t, 1, 1, LedgerEvent{ID: "ev-1", OrderID: "ord-1", AmountCents: 1000})
	candDiffPayload := mustEncodeEventFrame(t, 1, 1, LedgerEvent{ID: "ev-1", OrderID: "ord-1", AmountCents: 999})
	diffPayload, err := DifferentialCompare(refA, candDiffPayload)
	if err != nil {
		t.Fatalf("DifferentialCompare payload diff returned error: %v", err)
	}
	if diffPayload.Equal || len(diffPayload.Mismatches) == 0 {
		t.Fatalf("payload mismatch was missed: %+v", diffPayload)
	}

	// Same count, Seq, and Payload, different Kind -> MUST report Equal=false.
	candDiffKind := mustEncodeEventFrame(t, 2, 1, LedgerEvent{ID: "ev-1", OrderID: "ord-1", AmountCents: 1000})
	diffKind, err := DifferentialCompare(refA, candDiffKind)
	if err != nil {
		t.Fatalf("DifferentialCompare kind diff returned error: %v", err)
	}
	if diffKind.Equal || len(diffKind.Mismatches) == 0 {
		t.Fatalf("kind mismatch was missed: %+v", diffKind)
	}

	// Multiple mismatches across 6 frames + count diff: output order MUST be 100% deterministic.
	var refMulti, candMulti []byte
	for i := uint64(0); i < 6; i++ {
		refMulti = append(refMulti, mustEncodeEventFrame(t, 1, i+1, LedgerEvent{ID: "ev", OrderID: "o", AmountCents: int64(i * 100)})...)
		candMulti = append(candMulti, mustEncodeEventFrame(t, 2, i+100, LedgerEvent{ID: "ev", OrderID: "o", AmountCents: int64(i*100 + 1)})...)
	}
	candMulti = append(candMulti, mustEncodeEventFrame(t, 3, 999, LedgerEvent{ID: "extra", OrderID: "o", AmountCents: 1})...)

	baseline, err := DifferentialCompare(refMulti, candMulti)
	if err != nil {
		t.Fatalf("DifferentialCompare multi failed: %v", err)
	}
	if baseline.Equal || len(baseline.Mismatches) < 6 {
		t.Fatalf("expected >=6 mismatches, got %+v", baseline)
	}
	for run := range 25 {
		again, err := DifferentialCompare(refMulti, candMulti)
		if err != nil {
			t.Fatalf("run %d error: %v", run, err)
		}
		if !slices.Equal(again.Mismatches, baseline.Mismatches) {
			t.Fatalf("nondeterministic Mismatches ordering on run %d:\ngot:  %v\nwant: %v", run, again.Mismatches, baseline.Mismatches)
		}
	}
}
