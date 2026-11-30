package a02harness

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"slices"
	"testing"
)

func TestAcceptanceA_AllocateDiscountHamiltonAndTieBreak(t *testing.T) {
	// Equal subtotals: remainders tie -> lowest index wins extra pennies.
	equal3 := []LineItem{
		{SKU: "A", SubtotalCents: 100},
		{SKU: "B", SubtotalCents: 100},
		{SKU: "C", SubtotalCents: 100},
	}
	got1, err := AllocateDiscount(equal3, 100)
	if err != nil {
		t.Fatalf("AllocateDiscount(equal3, 100) failed: %v", err)
	}
	if !slices.Equal(got1, []int64{34, 33, 33}) {
		t.Fatalf("AllocateDiscount(equal3, 100) = %v, want [34 33 33]", got1)
	}

	got2, err := AllocateDiscount(equal3, 200)
	if err != nil {
		t.Fatalf("AllocateDiscount(equal3, 200) failed: %v", err)
	}
	if !slices.Equal(got2, []int64{67, 67, 66}) {
		t.Fatalf("AllocateDiscount(equal3, 200) = %v, want [67 67 66]", got2)
	}

	// Distinct remainders: highest remainder gets extra penny regardless of index.
	// Subtotals: 10, 20, 70 (total 100), discount = 3:
	// Exact shares: 0.30, 0.60, 2.10 -> base [0, 0, 2], rem [30, 60, 10] -> extra penny to index 1 -> [0, 1, 2].
	unequal := []LineItem{
		{SKU: "S1", SubtotalCents: 10},
		{SKU: "S2", SubtotalCents: 20},
		{SKU: "S3", SubtotalCents: 70},
	}
	got3, err := AllocateDiscount(unequal, 3)
	if err != nil {
		t.Fatalf("AllocateDiscount(unequal, 3) failed: %v", err)
	}
	if !slices.Equal(got3, []int64{0, 1, 2}) {
		t.Fatalf("AllocateDiscount(unequal, 3) = %v, want [0 1 2]", got3)
	}

	// Huge amounts that overflow naive int64 (discount * subtotal) AND lose float64 precision.
	huge := []LineItem{
		{SKU: "H1", SubtotalCents: math.MaxInt64 / 4},
		{SKU: "H2", SubtotalCents: math.MaxInt64 / 4},
		{SKU: "H3", SubtotalCents: math.MaxInt64 / 4},
	}
	gotHuge, err := AllocateDiscount(huge, 10)
	if err != nil {
		t.Fatalf("AllocateDiscount(huge, 10) failed: %v", err)
	}
	if !slices.Equal(gotHuge, []int64{4, 3, 3}) {
		t.Fatalf("AllocateDiscount(huge, 10) = %v, want [4 3 3]", gotHuge)
	}

	// Zero total with zero discount.
	zeros := []LineItem{
		{SKU: "Z1", SubtotalCents: 0},
		{SKU: "Z2", SubtotalCents: 0},
	}
	gotZero, err := AllocateDiscount(zeros, 0)
	if err != nil {
		t.Fatalf("AllocateDiscount(zeros, 0) failed: %v", err)
	}
	if !slices.Equal(gotZero, []int64{0, 0}) {
		t.Fatalf("AllocateDiscount(zeros, 0) = %v, want [0 0]", gotZero)
	}

	// Full discount == total returns exact subtotals.
	gotFull, err := AllocateDiscount(unequal, 100)
	if err != nil {
		t.Fatalf("AllocateDiscount(unequal, 100) failed: %v", err)
	}
	if !slices.Equal(gotFull, []int64{10, 20, 70}) {
		t.Fatalf("AllocateDiscount(unequal, 100) = %v, want [10 20 70]", gotFull)
	}
}

func TestAcceptanceA_AllocateDiscountValidationErrors(t *testing.T) {
	if _, err := AllocateDiscount(nil, 0); !errors.Is(err, ErrEmptyLines) {
		t.Fatalf("empty lines err = %v, want ErrEmptyLines", err)
	}
	if _, err := AllocateDiscount([]LineItem{{SKU: "A", SubtotalCents: 100}}, -1); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("negative discount err = %v, want ErrInvalidAmount", err)
	}
	if _, err := AllocateDiscount([]LineItem{{SKU: "A", SubtotalCents: -10}}, 0); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("negative subtotal err = %v, want ErrInvalidAmount", err)
	}
	if _, err := AllocateDiscount([]LineItem{{SKU: "A", SubtotalCents: 100}}, 101); !errors.Is(err, ErrDiscountExceedsTotal) {
		t.Fatalf("discount > total err = %v, want ErrDiscountExceedsTotal", err)
	}
}

func TestAcceptanceA_BinaryFrameCodecRoundTripAndSecurity(t *testing.T) {
	f1 := Frame{Kind: 7, Seq: 0x0102030405060708, Payload: []byte("order-created:ord-1")}
	f2 := Frame{Kind: 9, Seq: 99, Payload: nil}

	b1, err := EncodeFrame(f1)
	if err != nil {
		t.Fatalf("EncodeFrame(f1) failed: %v", err)
	}
	b2, err := EncodeFrame(f2)
	if err != nil {
		t.Fatalf("EncodeFrame(f2) failed: %v", err)
	}

	// Check exact wire layout for f1: 16B header + len(payload) + 4B CRC.
	if len(b1) != 16+len(f1.Payload)+4 {
		t.Fatalf("len(b1) = %d, want %d", len(b1), 16+len(f1.Payload)+4)
	}
	if b1[0] != 'O' || b1[1] != 'P' || b1[2] != 1 || b1[3] != 7 {
		t.Fatalf("unexpected header prefix: %x", b1[:4])
	}

	stream := append(slices.Clone(b1), b2...)
	dec1, rem1, err := DecodeFrame(stream)
	if err != nil {
		t.Fatalf("DecodeFrame(1) failed: %v", err)
	}
	if dec1.Kind != f1.Kind || dec1.Seq != f1.Seq || !bytes.Equal(dec1.Payload, f1.Payload) {
		t.Fatalf("dec1 = %+v, want %+v", dec1, f1)
	}
	dec2, rem2, err := DecodeFrame(rem1)
	if err != nil {
		t.Fatalf("DecodeFrame(2) failed: %v", err)
	}
	if dec2.Kind != f2.Kind || dec2.Seq != f2.Seq || len(dec2.Payload) != 0 || len(rem2) != 0 {
		t.Fatalf("dec2 = %+v, rem2=%d", dec2, len(rem2))
	}

	// Payload slice returned by DecodeFrame must not alias input buffer.
	stream[16] ^= 0xFF
	if !bytes.Equal(dec1.Payload, f1.Payload) {
		t.Fatal("DecodeFrame returned Payload aliasing input buffer")
	}

	// Single-bit flip in header, payload, and CRC must fail with ErrCorruptFrame.
	for _, pos := range []int{0, 2, 3, 10, 16, len(b1) - 1} {
		corrupt := slices.Clone(b1)
		corrupt[pos] ^= 0x01
		if _, _, err := DecodeFrame(corrupt); !errors.Is(err, ErrCorruptFrame) {
			t.Fatalf("bit flip at byte %d: err = %v, want ErrCorruptFrame", pos, err)
		}
	}

	// Truncated frame must fail with ErrCorruptFrame.
	for _, cut := range []int{0, 5, 19, len(b1) - 1} {
		if _, _, err := DecodeFrame(b1[:cut]); !errors.Is(err, ErrCorruptFrame) {
			t.Fatalf("truncated at %d: err = %v, want ErrCorruptFrame", cut, err)
		}
	}

	// EncodeFrame must reject oversized payload.
	oversized := Frame{Kind: 1, Seq: 1, Payload: make([]byte, MaxFramePayloadBytes+1)}
	if _, err := EncodeFrame(oversized); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("EncodeFrame oversized err = %v, want ErrFrameTooLarge", err)
	}

	// DecodeFrame must reject malicious huge length header with ErrFrameTooLarge without OOM.
	malicious := make([]byte, 20)
	malicious[0], malicious[1], malicious[2], malicious[3] = 'O', 'P', 1, 1
	binary.BigEndian.PutUint32(malicious[12:16], 0xFFFFFFFF)
	if _, _, err := DecodeFrame(malicious); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("DecodeFrame malicious 0xFFFFFFFF length err = %v, want ErrFrameTooLarge", err)
	}

	// DecodeFrame must reject full valid-CRC frame whose payload exceeds MaxFramePayloadBytes.
	fullOversized := make([]byte, 16+MaxFramePayloadBytes+1+4)
	fullOversized[0], fullOversized[1], fullOversized[2], fullOversized[3] = 'O', 'P', 1, 2
	binary.BigEndian.PutUint64(fullOversized[4:12], 42)
	binary.BigEndian.PutUint32(fullOversized[12:16], MaxFramePayloadBytes+1)
	crc := crc32.ChecksumIEEE(fullOversized[:len(fullOversized)-4])
	binary.BigEndian.PutUint32(fullOversized[len(fullOversized)-4:], crc)
	if _, _, err := DecodeFrame(fullOversized); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("DecodeFrame full oversized frame err = %v, want ErrFrameTooLarge", err)
	}
}
