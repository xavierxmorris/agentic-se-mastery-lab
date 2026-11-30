package a02harness

import (
	"bytes"
	"fmt"
)

// LedgerEvent represents a financial replay event commonly encoded inside Frame payloads.
type LedgerEvent struct {
	ID          string `json:"id"`
	OrderID     string `json:"order_id"`
	AmountCents int64  `json:"amount_cents"`
}

// ReplayDiff describes the deterministic comparison between a reference and candidate frame stream.
type ReplayDiff struct {
	Equal      bool
	Mismatches []string
}

func decodeAllFramesStrict(streamName string, data []byte) ([]Frame, error) {
	var frames []Frame
	rem := data
	for idx := 0; len(rem) > 0; idx++ {
		frame, next, err := DecodeFrame(rem)
		if err != nil {
			return nil, fmt.Errorf("%s stream decode failed at frame %d (remaining=%d bytes): %w", streamName, idx, len(rem), err)
		}
		frames = append(frames, frame)
		rem = next
	}
	return frames, nil
}

// DifferentialCompare strictly decodes both binary Frame streams (failing closed on any
// corruption or trailing bytes) and produces a 100% deterministic, ordered comparison of
// frame count, Kind, Seq, and exact Payload bytes.
func DifferentialCompare(referenceFrames, candidateFrames []byte) (ReplayDiff, error) {
	ref, err := decodeAllFramesStrict("reference", referenceFrames)
	if err != nil {
		return ReplayDiff{}, err
	}
	cand, err := decodeAllFramesStrict("candidate", candidateFrames)
	if err != nil {
		return ReplayDiff{}, err
	}

	var mismatches []string
	if len(ref) != len(cand) {
		mismatches = append(mismatches, fmt.Sprintf("frame count mismatch: reference=%d candidate=%d", len(ref), len(cand)))
	}

	shared := min(len(ref), len(cand))
	for i := range shared {
		if ref[i].Kind != cand[i].Kind {
			mismatches = append(mismatches, fmt.Sprintf("frame[%d] kind mismatch: reference=%d candidate=%d", i, ref[i].Kind, cand[i].Kind))
		}
		if ref[i].Seq != cand[i].Seq {
			mismatches = append(mismatches, fmt.Sprintf("frame[%d] seq mismatch: reference=%d candidate=%d", i, ref[i].Seq, cand[i].Seq))
		}
		if !bytes.Equal(ref[i].Payload, cand[i].Payload) {
			mismatches = append(mismatches, fmt.Sprintf("frame[%d] payload mismatch: reference=%x candidate=%x", i, ref[i].Payload, cand[i].Payload))
		}
	}

	for i := shared; i < len(ref); i++ {
		mismatches = append(mismatches, fmt.Sprintf("frame[%d] missing in candidate (kind=%d seq=%d)", i, ref[i].Kind, ref[i].Seq))
	}
	for i := shared; i < len(cand); i++ {
		mismatches = append(mismatches, fmt.Sprintf("frame[%d] unexpected in candidate (kind=%d seq=%d)", i, cand[i].Kind, cand[i].Seq))
	}

	return ReplayDiff{
		Equal:      len(mismatches) == 0,
		Mismatches: mismatches,
	}, nil
}
