package a02harness

import "errors"

// Sentinel errors forming the public contract for Module A02.
var (
	ErrNotImplemented       = errors.New("not implemented")
	ErrEmptyLines           = errors.New("lines cannot be empty")
	ErrInvalidAmount        = errors.New("invalid monetary amount")
	ErrDiscountExceedsTotal = errors.New("discount exceeds total subtotal")
	ErrCorruptFrame         = errors.New("corrupt binary frame")
	ErrFrameTooLarge        = errors.New("frame payload exceeds maximum size")
)

// MaxFramePayloadBytes is the hard upper bound on a single binary frame payload (64 KiB).
const MaxFramePayloadBytes = 64 * 1024

// LineItem represents a single order line participating in proportional discount allocation.
type LineItem struct {
	SKU           string
	SubtotalCents int64
}

// AllocateDiscount distributes discountCents across lines using exact Largest-Remainder
// (Hamilton) proportional allocation with zero floating-point arithmetic.
//
// Contract:
//   - Rejects empty lines with ErrEmptyLines.
//   - Rejects negative discountCents or any negative line SubtotalCents with ErrInvalidAmount.
//   - Rejects discountCents > sum(SubtotalCents) with ErrDiscountExceedsTotal.
//   - When total == 0 and discountCents == 0, returns a zero-filled slice of len(lines).
//   - Uses pure integer / math/big arithmetic (zero float32/float64).
//   - Base share = floor(discountCents * subtotal_i / total);
//     Remainder  = (discountCents * subtotal_i) % total.
//   - Distributes leftover pennies (+1 each) to highest remainders, breaking ties
//     deterministically by lowest slice index i.
//   - Invariants: sum(alloc) == discountCents and 0 <= alloc[i] <= lines[i].SubtotalCents.
func AllocateDiscount(lines []LineItem, discountCents int64) ([]int64, error) {
	return nil, ErrNotImplemented
}

// Frame is a binary length-prefixed OrderPulse event frame.
//
// Wire layout (big-endian):
//
//	[magic 2B "OP"][version 1B = 1][kind 1B][seq 8B BE][len 4B BE][payload len B][crc32 4B BE]
//
// CRC32 is IEEE CRC-32 computed over header + payload bytes (everything preceding the 4B CRC).
type Frame struct {
	Kind    uint8
	Seq     uint64
	Payload []byte
}

// EncodeFrame serializes f into its binary wire representation.
// Rejects payloads exceeding MaxFramePayloadBytes with ErrFrameTooLarge.
func EncodeFrame(f Frame) ([]byte, error) {
	return nil, ErrNotImplemented
}

// DecodeFrame decodes a single Frame from the start of data and returns (frame, remaining, err).
//
// Contract:
//   - Validates minimum frame length (20 bytes), magic "OP", and version == 1 (ErrCorruptFrame).
//   - Checks declared payload length <= MaxFramePayloadBytes (ErrFrameTooLarge) BEFORE any
//     payload allocation or unchecked slicing.
//   - Validates full frame availability in data (ErrCorruptFrame).
//   - Validates IEEE CRC32 checksum over header + payload (ErrCorruptFrame).
//   - Returns a freshly copied Payload slice and the exact unconsumed tail slice.
func DecodeFrame(data []byte) (Frame, []byte, error) {
	return Frame{}, nil, ErrNotImplemented
}
