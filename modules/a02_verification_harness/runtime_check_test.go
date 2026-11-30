package a02harness

import (
	"bytes"
	"encoding/binary"
	"go/ast"
	"go/parser"
	"go/token"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestRuntime_LearnerDefinesNativeFuzzHarnessAndNoFloats(t *testing.T) {
	fset := token.NewFileSet()

	// 1. Verify learner_test.go defines at least one native Go Fuzz*(f *testing.F) function.
	learnerAST, err := parser.ParseFile(fset, "learner_test.go", nil, 0)
	if err != nil {
		t.Fatalf("failed to parse learner_test.go: %v", err)
	}

	foundFuzz := false
	for _, decl := range learnerAST.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil {
			continue
		}
		if !strings.HasPrefix(fn.Name.Name, "Fuzz") {
			continue
		}
		if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
			continue
		}
		star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		pkgIdent, ok := sel.X.(*ast.Ident)
		if ok && pkgIdent.Name == "testing" && sel.Sel.Name == "F" {
			foundFuzz = true
			break
		}
	}
	if !foundFuzz {
		t.Fatal("learner_test.go must define at least one native Go fuzz harness: func Fuzz*(f *testing.F)")
	}

	// 2. Verify drill_a_core.go uses zero floating-point types in discount allocation.
	coreAST, err := parser.ParseFile(fset, "drill_a_core.go", nil, 0)
	if err != nil {
		t.Fatalf("failed to parse drill_a_core.go: %v", err)
	}
	ast.Inspect(coreAST, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if id.Name == "float32" || id.Name == "float64" {
			pos := fset.Position(id.Pos())
			t.Errorf("drill_a_core.go:%d uses forbidden floating-point type %q", pos.Line, id.Name)
		}
		return true
	})
}

func TestRuntime_PropertyInvariants1000Trials(t *testing.T) {
	rng := rand.New(rand.NewPCG(2026, 2027))

	// 1,000 deterministic property tests for AllocateDiscount.
	for trial := range 1000 {
		n := 1 + rng.IntN(12)
		lines := make([]LineItem, n)
		total := new(big.Int)
		var totalInt64 int64
		for i := range n {
			var sub int64
			switch rng.IntN(4) {
			case 0:
				sub = 0
			case 1:
				sub = int64(rng.IntN(50))
			case 2:
				sub = int64(rng.IntN(1_000_000))
			default:
				sub = int64(rng.IntN(1_000_000_000))
			}
			lines[i] = LineItem{SKU: "SKU", SubtotalCents: sub}
			total.Add(total, big.NewInt(sub))
			totalInt64 += sub
		}

		var discount int64
		if totalInt64 > 0 {
			discount = rng.Int64N(totalInt64 + 1)
		}

		alloc, err := AllocateDiscount(lines, discount)
		if err != nil {
			t.Fatalf("trial %d: AllocateDiscount unexpected error: %v", trial, err)
		}
		if len(alloc) != n {
			t.Fatalf("trial %d: len(alloc)=%d, want %d", trial, len(alloc), n)
		}

		var sum int64
		for i, a := range alloc {
			if a < 0 || a > lines[i].SubtotalCents {
				t.Fatalf("trial %d line %d: alloc=%d out of bounds [0, %d]", trial, i, a, lines[i].SubtotalCents)
			}
			sum += a
			if total.Sign() > 0 {
				num := new(big.Int).Mul(big.NewInt(discount), big.NewInt(lines[i].SubtotalCents))
				base := new(big.Int).Quo(num, total).Int64()
				if a != base && a != base+1 {
					t.Fatalf("trial %d line %d: alloc=%d violates Hamilton quota [%d, %d]", trial, i, a, base, base+1)
				}
			}
		}
		if sum != discount {
			t.Fatalf("trial %d: conservation violated: sum=%d != discount=%d", trial, sum, discount)
		}
	}

	// 1,000 deterministic property tests for EncodeFrame/DecodeFrame round-trip & bit-flip rejection.
	for trial := range 1000 {
		payloadLen := rng.IntN(512)
		payload := make([]byte, payloadLen)
		for i := range payload {
			payload[i] = byte(rng.Uint32())
		}
		tailLen := rng.IntN(17)
		tail := make([]byte, tailLen)
		for i := range tail {
			tail[i] = byte(rng.Uint32())
		}

		want := Frame{
			Kind:    uint8(rng.Uint32()),
			Seq:     rng.Uint64(),
			Payload: payload,
		}
		encoded, err := EncodeFrame(want)
		if err != nil {
			t.Fatalf("trial %d: EncodeFrame failed: %v", trial, err)
		}

		combined := append(slices.Clone(encoded), tail...)
		got, rem, err := DecodeFrame(combined)
		if err != nil {
			t.Fatalf("trial %d: DecodeFrame failed: %v", trial, err)
		}
		if got.Kind != want.Kind || got.Seq != want.Seq || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("trial %d: round-trip frame mismatch", trial)
		}
		if !bytes.Equal(rem, tail) {
			t.Fatalf("trial %d: trailing bytes mismatch", trial)
		}

		// Flip 1 random bit anywhere in the frame and verify error + zero panic.
		corrupt := slices.Clone(encoded)
		byteIdx := rng.IntN(len(corrupt))
		bitMask := byte(1 << uint(rng.IntN(8)))
		corrupt[byteIdx] ^= bitMask
		if _, _, err := DecodeFrame(corrupt); err == nil {
			t.Fatalf("trial %d: 1-bit flip at byte %d mask 0x%02x was NOT detected!", trial, byteIdx, bitMask)
		}

		// Feed random adversarial buffers into DecodeFrame; must never panic.
		fuzzLen := rng.IntN(64)
		fuzzBuf := make([]byte, fuzzLen)
		for i := range fuzzBuf {
			fuzzBuf[i] = byte(rng.Uint32())
		}
		if fuzzLen >= 16 && trial%5 == 0 {
			fuzzBuf[0], fuzzBuf[1], fuzzBuf[2] = 'O', 'P', 1
			binary.BigEndian.PutUint32(fuzzBuf[12:16], uint32(MaxFramePayloadBytes+1+rng.IntN(10000)))
		}
		_, _, _ = DecodeFrame(fuzzBuf)
	}
}
