package a02harness

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestAllocateDiscount_ConservesExactPennies(t *testing.T) {
	lines := []LineItem{
		{SKU: "A", SubtotalCents: 100},
		{SKU: "B", SubtotalCents: 100},
		{SKU: "C", SubtotalCents: 100},
	}

	alloc, err := AllocateDiscount(lines, 100)
	if err != nil {
		t.Fatalf("AllocateDiscount failed: %v", err)
	}
	var sum int64
	for i, a := range alloc {
		if a < 0 || a > lines[i].SubtotalCents {
			t.Fatalf("alloc[%d]=%d out of bounds [0, %d]", i, a, lines[i].SubtotalCents)
		}
		sum += a
	}
	if sum != 100 {
		t.Fatalf("conservation violated: sum=%d (alloc=%v), want 100", sum, alloc)
	}

	rng := rand.New(rand.NewPCG(7, 99))
	for trial := range 100 {
		n := 1 + rng.IntN(8)
		batch := make([]LineItem, n)
		var total int64
		for i := range n {
			sub := int64(rng.IntN(10000))
			batch[i] = LineItem{SKU: "X", SubtotalCents: sub}
			total += sub
		}
		var disc int64
		if total > 0 {
			disc = rng.Int64N(total + 1)
		}
		got, err := AllocateDiscount(batch, disc)
		if err != nil {
			t.Fatalf("trial %d unexpected error: %v", trial, err)
		}
		var s int64
		for i, v := range got {
			if v < 0 || v > batch[i].SubtotalCents {
				t.Fatalf("trial %d line %d out of bounds", trial, i)
			}
			s += v
		}
		if s != disc {
			t.Fatalf("trial %d sum=%d != disc=%d", trial, s, disc)
		}
	}
}

func TestAllocateDiscount_DeterministicLowestIndexTieBreak(t *testing.T) {
	lines := []LineItem{
		{SKU: "A", SubtotalCents: 100},
		{SKU: "B", SubtotalCents: 100},
		{SKU: "C", SubtotalCents: 100},
	}

	got1, err := AllocateDiscount(lines, 100)
	if err != nil {
		t.Fatalf("AllocateDiscount(100) failed: %v", err)
	}
	if !slices.Equal(got1, []int64{34, 33, 33}) {
		t.Fatalf("tie-break for 1 leftover penny: got %v, want [34 33 33]", got1)
	}

	got2, err := AllocateDiscount(lines, 200)
	if err != nil {
		t.Fatalf("AllocateDiscount(200) failed: %v", err)
	}
	if !slices.Equal(got2, []int64{67, 67, 66}) {
		t.Fatalf("tie-break for 2 leftover pennies: got %v, want [67 67 66]", got2)
	}
}

func TestDecodeFrame_DetectsSingleBitCorruption(t *testing.T) {
	orig := Frame{
		Kind:    4,
		Seq:     123456789,
		Payload: []byte("penny-exact-order-event"),
	}
	raw, err := EncodeFrame(orig)
	if err != nil {
		t.Fatalf("EncodeFrame failed: %v", err)
	}

	for i := range raw {
		corrupt := slices.Clone(raw)
		corrupt[i] ^= 0x01
		_, _, err := DecodeFrame(corrupt)
		if err == nil {
			t.Fatalf("bit flip at byte %d: expected error, got nil", i)
		}
		if i < 12 || i >= 16 {
			if !errors.Is(err, ErrCorruptFrame) {
				t.Fatalf("bit flip at byte %d: err = %v, want ErrCorruptFrame", i, err)
			}
		} else if !errors.Is(err, ErrCorruptFrame) && !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("bit flip at length byte %d: err = %v, want ErrCorruptFrame or ErrFrameTooLarge", i, err)
		}
	}
}

func TestFrameCodec_EnforcesMaxPayloadSize(t *testing.T) {
	oversized := Frame{
		Kind:    1,
		Seq:     1,
		Payload: make([]byte, MaxFramePayloadBytes+1),
	}
	if _, err := EncodeFrame(oversized); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("EncodeFrame oversized payload err = %v, want ErrFrameTooLarge", err)
	}

	// Manually build a full oversized frame with a valid CRC32 to test DecodeFrame directly.
	rawOversized := make([]byte, 16+MaxFramePayloadBytes+1+4)
	rawOversized[0], rawOversized[1], rawOversized[2], rawOversized[3] = 'O', 'P', 1, 1
	binary.BigEndian.PutUint64(rawOversized[4:12], 7)
	binary.BigEndian.PutUint32(rawOversized[12:16], MaxFramePayloadBytes+1)
	crc := crc32.ChecksumIEEE(rawOversized[:len(rawOversized)-4])
	binary.BigEndian.PutUint32(rawOversized[len(rawOversized)-4:], crc)

	if _, _, err := DecodeFrame(rawOversized); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("DecodeFrame oversized valid-CRC frame err = %v, want ErrFrameTooLarge", err)
	}

	// Header-only adversarial length claim must also reject with ErrFrameTooLarge before allocating.
	headerOnly := make([]byte, 20)
	headerOnly[0], headerOnly[1], headerOnly[2], headerOnly[3] = 'O', 'P', 1, 1
	binary.BigEndian.PutUint32(headerOnly[12:16], 0xFFFFFFFF)
	if _, _, err := DecodeFrame(headerOnly); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("DecodeFrame adversarial 0xFFFFFFFF header err = %v, want ErrFrameTooLarge", err)
	}
}

func TestAllocateDiscount_RejectsInvalidInputs(t *testing.T) {
	if _, err := AllocateDiscount(nil, 0); !errors.Is(err, ErrEmptyLines) {
		t.Fatalf("empty lines err = %v, want ErrEmptyLines", err)
	}
	if _, err := AllocateDiscount([]LineItem{{SKU: "A", SubtotalCents: 10}}, 11); !errors.Is(err, ErrDiscountExceedsTotal) {
		t.Fatalf("discount > total err = %v, want ErrDiscountExceedsTotal", err)
	}
	if _, err := AllocateDiscount([]LineItem{{SKU: "A", SubtotalCents: -1}}, 0); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("negative subtotal err = %v, want ErrInvalidAmount", err)
	}
	if _, err := AllocateDiscount([]LineItem{{SKU: "A", SubtotalCents: 10}}, -1); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("negative discount err = %v, want ErrInvalidAmount", err)
	}
}

func FuzzDecodeFrame(f *testing.F) {
	if validEmpty, err := EncodeFrame(Frame{Kind: 1, Seq: 0, Payload: nil}); err == nil {
		f.Add(validEmpty)
	}
	if validPayload, err := EncodeFrame(Frame{Kind: 9, Seq: 42, Payload: []byte("hello-orderpulse")}); err == nil {
		f.Add(validPayload)
		badCRC := slices.Clone(validPayload)
		badCRC[len(badCRC)-1] ^= 0xFF
		f.Add(badCRC)
	}
	f.Add([]byte{})
	f.Add([]byte("OP\x01\x00"))
	badLen := make([]byte, 20)
	badLen[0], badLen[1], badLen[2] = 'O', 'P', 1
	binary.BigEndian.PutUint32(badLen[12:16], 0xFFFFFFFF)
	f.Add(badLen)

	f.Fuzz(func(t *testing.T, data []byte) {
		frame, rem, err := DecodeFrame(data)
		if err != nil {
			return
		}
		if len(frame.Payload) > MaxFramePayloadBytes {
			t.Fatalf("decoded payload length %d exceeds MaxFramePayloadBytes", len(frame.Payload))
		}
		consumed := len(data) - len(rem)
		if consumed < 20 || consumed > len(data) {
			t.Fatalf("invalid consumed byte count %d for input len %d", consumed, len(data))
		}
		reencoded, err := EncodeFrame(frame)
		if err != nil {
			t.Fatalf("re-encoding decoded valid frame failed: %v", err)
		}
		if !bytes.Equal(reencoded, data[:consumed]) {
			t.Fatalf("round-trip byte mismatch on decoded frame")
		}
	})
}
