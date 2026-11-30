//go:build ignore

package a02harness

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math/big"
	"slices"
)

// MUTANT m2: Breaks tie-breaking in AllocateDiscount by selecting the highest index
// instead of the lowest index when remainders are equal.

var (
	ErrNotImplemented       = errors.New("not implemented")
	ErrEmptyLines           = errors.New("lines cannot be empty")
	ErrInvalidAmount        = errors.New("invalid monetary amount")
	ErrDiscountExceedsTotal = errors.New("discount exceeds total subtotal")
	ErrCorruptFrame         = errors.New("corrupt binary frame")
	ErrFrameTooLarge        = errors.New("frame payload exceeds maximum size")
)

const MaxFramePayloadBytes = 64 * 1024

const (
	frameMagic0     = 'O'
	frameMagic1     = 'P'
	frameVersion    = 1
	frameHeaderSize = 16
	frameCRCSize    = 4
	frameMinSize    = frameHeaderSize + frameCRCSize
)

type LineItem struct {
	SKU           string
	SubtotalCents int64
}

type remainderEntry struct {
	idx int
	rem *big.Int
}

func AllocateDiscount(lines []LineItem, discountCents int64) ([]int64, error) {
	if len(lines) == 0 {
		return nil, ErrEmptyLines
	}
	if discountCents < 0 {
		return nil, fmt.Errorf("%w: negative discount %d", ErrInvalidAmount, discountCents)
	}

	total := new(big.Int)
	for i, line := range lines {
		if line.SubtotalCents < 0 {
			return nil, fmt.Errorf("%w: line %d negative subtotal %d", ErrInvalidAmount, i, line.SubtotalCents)
		}
		total.Add(total, big.NewInt(line.SubtotalCents))
	}

	bigDiscount := big.NewInt(discountCents)
	if bigDiscount.Cmp(total) > 0 {
		return nil, fmt.Errorf("%w: discount %d > total %s", ErrDiscountExceedsTotal, discountCents, total.String())
	}

	alloc := make([]int64, len(lines))
	if total.Sign() == 0 || discountCents == 0 {
		return alloc, nil
	}

	entries := make([]remainderEntry, len(lines))
	var baseSum int64
	for i, line := range lines {
		num := new(big.Int).Mul(bigDiscount, big.NewInt(line.SubtotalCents))
		quot, rem := new(big.Int).QuoRem(num, total, new(big.Int))
		q := quot.Int64()
		alloc[i] = q
		baseSum += q
		entries[i] = remainderEntry{idx: i, rem: rem}
	}

	leftover := discountCents - baseSum
	if leftover > 0 {
		slices.SortFunc(entries, func(a, b remainderEntry) int {
			if c := b.rem.Cmp(a.rem); c != 0 {
				return c
			}
			// BUG(m2): breaks equal-remainder ties in favor of highest index instead of lowest index.
			return cmp.Compare(b.idx, a.idx)
		})
		for j := int64(0); j < leftover; j++ {
			alloc[entries[j].idx]++
		}
	}

	return alloc, nil
}

type Frame struct {
	Kind    uint8
	Seq     uint64
	Payload []byte
}

func EncodeFrame(f Frame) ([]byte, error) {
	if len(f.Payload) > MaxFramePayloadBytes {
		return nil, fmt.Errorf("%w: payload length %d exceeds %d", ErrFrameTooLarge, len(f.Payload), MaxFramePayloadBytes)
	}

	crcOffset := frameHeaderSize + len(f.Payload)
	buf := make([]byte, crcOffset+frameCRCSize)
	buf[0] = frameMagic0
	buf[1] = frameMagic1
	buf[2] = frameVersion
	buf[3] = f.Kind
	binary.BigEndian.PutUint64(buf[4:12], f.Seq)
	binary.BigEndian.PutUint32(buf[12:16], uint32(len(f.Payload)))
	copy(buf[frameHeaderSize:crcOffset], f.Payload)

	sum := crc32.ChecksumIEEE(buf[:crcOffset])
	binary.BigEndian.PutUint32(buf[crcOffset:], sum)
	return buf, nil
}

func DecodeFrame(data []byte) (Frame, []byte, error) {
	if len(data) < frameMinSize {
		return Frame{}, nil, fmt.Errorf("%w: frame too short (%d bytes)", ErrCorruptFrame, len(data))
	}
	if data[0] != frameMagic0 || data[1] != frameMagic1 {
		return Frame{}, nil, fmt.Errorf("%w: invalid magic 0x%02x%02x", ErrCorruptFrame, data[0], data[1])
	}
	if data[2] != frameVersion {
		return Frame{}, nil, fmt.Errorf("%w: unsupported version %d", ErrCorruptFrame, data[2])
	}

	payloadLen := binary.BigEndian.Uint32(data[12:16])
	if payloadLen > MaxFramePayloadBytes {
		return Frame{}, nil, fmt.Errorf("%w: declared length %d exceeds %d", ErrFrameTooLarge, payloadLen, MaxFramePayloadBytes)
	}

	crcOffset := frameHeaderSize + int(payloadLen)
	totalLen := crcOffset + frameCRCSize
	if len(data) < totalLen {
		return Frame{}, nil, fmt.Errorf("%w: truncated payload (need %d bytes, have %d)", ErrCorruptFrame, totalLen, len(data))
	}

	wantCRC := binary.BigEndian.Uint32(data[crcOffset:totalLen])
	gotCRC := crc32.ChecksumIEEE(data[:crcOffset])
	if gotCRC != wantCRC {
		return Frame{}, nil, fmt.Errorf("%w: crc32 mismatch (got 0x%08x, want 0x%08x)", ErrCorruptFrame, gotCRC, wantCRC)
	}

	payload := make([]byte, payloadLen)
	copy(payload, data[frameHeaderSize:crcOffset])

	frame := Frame{
		Kind:    data[3],
		Seq:     binary.BigEndian.Uint64(data[4:12]),
		Payload: payload,
	}
	return frame, data[totalLen:], nil
}
