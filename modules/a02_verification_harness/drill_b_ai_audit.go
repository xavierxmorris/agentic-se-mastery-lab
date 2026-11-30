package a02harness

import "fmt"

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

// DifferentialCompare decodes two concatenated binary Frame streams and compares them
// deterministically across frame count, Kind, Seq, and full Payload bytes.
//
// AUDIT TARGET (Drill B): This starter contains plausible AI-generated code with 4 subtle
// verification-harness defects. Find and fix every violation:
//  1. Silently swallows DecodeFrame errors (vacuous pass on corrupt data!).
//  2. Only compares frame count and Seq, ignoring Kind and Payload content.
//  3. Collects mismatches in a map and iterates over it nondeterministically.
//  4. Silently ignores trailing garbage bytes shorter than a frame header.
func DifferentialCompare(referenceFrames, candidateFrames []byte) (ReplayDiff, error) {
	ref := decodeLenient(referenceFrames)
	cand := decodeLenient(candidateFrames)

	mismatchMap := make(map[string]string)
	if len(ref) != len(cand) {
		mismatchMap["count"] = fmt.Sprintf("frame count mismatch: reference=%d candidate=%d", len(ref), len(cand))
	}

	limit := min(len(ref), len(cand))
	for i := range limit {
		if ref[i].Seq != cand[i].Seq {
			key := fmt.Sprintf("seq-%d", i)
			mismatchMap[key] = fmt.Sprintf("frame[%d] seq mismatch: reference=%d candidate=%d", i, ref[i].Seq, cand[i].Seq)
		}
	}

	mismatches := make([]string, 0, len(mismatchMap))
	for _, msg := range mismatchMap {
		mismatches = append(mismatches, msg)
	}

	return ReplayDiff{
		Equal:      len(mismatches) == 0,
		Mismatches: mismatches,
	}, nil
}

func decodeLenient(stream []byte) []Frame {
	var out []Frame
	rem := stream
	for len(rem) >= 20 {
		f, next, err := DecodeFrame(rem)
		if err != nil {
			break
		}
		out = append(out, f)
		rem = next
	}
	return out
}
