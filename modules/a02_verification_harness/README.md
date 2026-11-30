# Module A02 — Verification Harnesses, Native Fuzzing (`testing.F`) & Anti-Vacuous Testing

**Package:** `a02harness`  
**Domain:** OrderPulse penny-exact discount allocator, binary event frame codec & differential replay comparator  
**Core Theme:** Mathematical property invariants, crash-safe binary parsing, native Go fuzzing, and anti-vacuous verification harnesses.

---

## Why This Module Matters in the Agentic Era

When agents write tests or verification tools, two subtle failures silently destroy confidence:
1. **Vacuous passes:** A diff/replay tool swallows decode errors (`break`/`continue`) so two corrupt streams report `Equal: true`, or a test checks only happy-path divisible numbers (`100 / 2`) and misses penny-loss bugs.
2. **Untrusted-length binary hazards:** A binary decoder allocates `make([]byte, headerLen)` before checking `headerLen <= MaxFramePayloadBytes` and `headerLen <= len(remaining)`, turning a 20-byte malicious packet (`len = 0xFFFFFFFF`) into an instant OOM crash.

In this module you build penny-exact financial math, a hardened CRC32-protected binary frame codec, native Go fuzzing + property tests, and audit an AI-authored differential replay harness.

---

## Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`)

**Mode:** AI OFF — implement from specification alone.

### Sentinel Errors & Constants
- `ErrNotImplemented`
- `ErrEmptyLines`
- `ErrInvalidAmount`
- `ErrDiscountExceedsTotal`
- `ErrCorruptFrame`
- `ErrFrameTooLarge`
- `const MaxFramePayloadBytes = 64 * 1024`

### 1. Exact Proportional Discount Allocator (`AllocateDiscount`)
```go
type LineItem struct {
    SKU           string
    SubtotalCents int64
}

func AllocateDiscount(lines []LineItem, discountCents int64) ([]int64, error)
```

Contract:
1. Reject `len(lines) == 0` with `ErrEmptyLines`.
2. Reject `discountCents < 0` or any `line.SubtotalCents < 0` with `ErrInvalidAmount`.
3. Reject `discountCents > sum(SubtotalCents)` with `ErrDiscountExceedsTotal`.
4. If `total == 0` and `discountCents == 0`, return a zero-filled `[]int64` of length `len(lines)`.
5. Use **pure integer / `math/big` arithmetic** (ZERO `float32`/`float64`! Note that naive `int64` multiplication `discountCents * subtotal` can overflow on large amounts, whereas `math/big` is exact).
6. **Largest-Remainder (Hamilton) method:**
   - Base share: `floor(discountCents * subtotal_i / total)`
   - Remainder: `(discountCents * subtotal_i) % total`
   - Distribute `leftover = discountCents - sum(base)` remaining pennies (`+1` each) to lines with the **largest remainders**.
   - Break equal-remainder ties deterministically by **lowest slice index `i`**.
7. **Invariants:** `sum(alloc) == discountCents` and `0 <= alloc[i] <= lines[i].SubtotalCents` for every `i`.

### 2. Binary Length-Prefixed Event Frame Codec (`EncodeFrame`, `DecodeFrame`)
```go
type Frame struct {
    Kind    uint8
    Seq     uint64
    Payload []byte
}
```

Wire format (all multi-byte integers are **big-endian**):

| Offset | Size | Field | Rule |
|---|---|---|---|
| `0..1` | 2 B | Magic | ASCII `"OP"` (`0x4F`, `0x50`) |
| `2` | 1 B | Version | `1` (`0x01`) |
| `3` | 1 B | Kind | `uint8` |
| `4..11` | 8 B | Seq | `uint64` big-endian |
| `12..15` | 4 B | Length | `uint32` big-endian payload length |
| `16..16+len-1` | `len` B | Payload | Raw payload bytes (`0 <= len <= MaxFramePayloadBytes`) |
| `16+len..16+len+3` | 4 B | CRC32 | IEEE CRC-32 (`hash/crc32.ChecksumIEEE`) over `header + payload` (`bytes[0 : 16+len]`) |

Contract:
- `EncodeFrame(f Frame) ([]byte, error)` rejects `len(f.Payload) > MaxFramePayloadBytes` with `ErrFrameTooLarge`.
- `DecodeFrame(data []byte) (Frame, []byte, error)`:
  - Validates minimum frame size (20 bytes), magic `"OP"`, and version `== 1` (`ErrCorruptFrame`).
  - Validates declared `length <= MaxFramePayloadBytes` (`ErrFrameTooLarge`) **before** checking full length or allocating any payload buffer!
  - Validates `len(data) >= 16 + length + 4` (`ErrCorruptFrame`).
  - Validates IEEE CRC32 checksum over header + payload (`ErrCorruptFrame`).
  - Returns a **freshly copied** `Payload` slice (never aliasing `data`) and the exact remaining tail slice `data[totalLen:]`.

### 3. Adversarial Tests + Native Fuzz Harness (`learner_test.go`)
Write at least **4** `Test*` functions **PLUS** a native Go fuzz test `func FuzzDecodeFrame(f *testing.F)` covering:
- Conservation of pennies (`sum(alloc) == discountCents`) on non-divisible splits and randomized batches
- Deterministic lowest-index tie-breaking on equal remainders (e.g. `[100, 100, 100]` with discount `100` -> `[34, 33, 33]`)
- Single-bit corruption detection across header, payload, and CRC bytes
- `MaxFramePayloadBytes` enforcement in both `EncodeFrame` and `DecodeFrame` (including header-only adversarial `0xFFFFFFFF` length claims)
- Native `FuzzDecodeFrame(f *testing.F)` verifying zero panics and exact round-trip consistency on valid decoded frames

---

## Drill B — Spec-First Agentic Audit (`drill_b_ai_audit.go`)

**Mode:** AI ON — audit and repair `DifferentialCompare(referenceFrames, candidateFrames []byte) (ReplayDiff, error)`.

The starter contains plausible AI-generated replay diff logic with 4 classic harness defects:
1. Silently stops on `DecodeFrame` errors (vacuous `Equal: true` on corrupt inputs!).
2. Compares only frame count and `Seq`, ignoring `Kind` and `Payload`.
3. Collects mismatches in a `map` and iterates over it nondeterministically.
4. Silently ignores trailing garbage bytes shorter than a 20-byte frame header.

### Contract
- Decode **every byte** of both `referenceFrames` and `candidateFrames` strictly via `DecodeFrame`. Return a non-nil error immediately on any corrupt frame, truncated frame, oversized frame, or trailing garbage byte(s).
- Two empty streams are valid and equal (`ReplayDiff{Equal: true}`).
- Compare frame count, and for every frame index compare `Kind`, `Seq`, and exact `Payload` bytes (`bytes.Equal`), reporting any missing/extra trailing frames cleanly.
- Produce a **100% deterministic**, slice-ordered `Mismatches` list (zero map iteration).

---

## Static & Runtime Gate Checks (Gate 5)
- `learner_test.go` MUST define at least one native Go `Fuzz*(f *testing.F)` function (verified via `go/ast`).
- `drill_a_core.go` MUST NOT use `float32` or `float64`.
- 1,000 deterministic `math/rand/v2` property trials verify penny conservation, Hamilton quota bounds, frame round-trip fidelity, 1-bit-flip detection, and zero panics under adversarial inputs.

---

## Running Verification

```powershell
# Format your edits
gofmt -w modules\a02_verification_harness

# Run the full 5-stage isolated evaluation gate
.\go.ps1 -Module a02
# or directly:
python scripts/eval_module.py a02
```
