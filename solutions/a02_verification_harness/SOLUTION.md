# Module A02 Solution Guide — Verification Harnesses, Native Fuzzing & Anti-Vacuous Testing

---

## 1. Mental Model

A test suite or replay comparator is only as trustworthy as its **invariants** and **failure sensitivity**:

1. **Property Invariants Beat Hand-Picked Examples:** Example tests like `AllocateDiscount([100, 100], 50) == [25, 25]` hide truncation bugs, tie-breaking bugs, and integer overflows. Mathematical properties—*conservation of money* ($\sum a_i = D$), *line bounds* ($0 \le a_i \le s_i$), and *Hamilton quota* ($\lfloor D s_i / T \rfloor \le a_i \le \lfloor D s_i / T \rfloor + 1$)—hold universally across all valid inputs and catch entire bug classes immediately.
2. **Untrusted Wire Framing Must Validate Sizes Before Allocating:** Any length-prefixed binary protocol is an attack surface. `DecodeFrame` checks minimum length, magic, version, `payloadLen <= MaxFramePayloadBytes`, `len(data) >= totalLen`, and CRC32 **in that strict order** before calling `make([]byte, payloadLen)`. A 20-byte malicious buffer claiming `0xFFFFFFFF` bytes is rejected in nanoseconds with zero heap allocation.
3. **Anti-Vacuous Harnesses Fail Loudly on Corrupt Evidence:** A differential replay harness that swallows decode errors (`break` on error) can certify a broken candidate as "100% matching" simply because both streams failed to parse at byte 0! Every byte of both streams must be accounted for—including a single trailing garbage byte—and mismatch reports must be deterministic so CI diffs never flake.
4. **Native Go Fuzzing (`testing.F`) Finds Edge Cases Humans Never Imagine:** Seeding `FuzzDecodeFrame` with valid frames, corrupted CRCs, truncated headers, and `0xFFFFFFFF` lengths lets Go's coverage-guided mutator hammer slice boundaries, integer conversions, and round-trip invariants continuously.

---

## 2. Drill A Step-by-Step Rationale (`drill_a_core.go`)

1. **Exact Hamilton Allocation (`AllocateDiscount`):**
   - Validates non-empty `lines` (`ErrEmptyLines`), non-negative `discountCents` and `SubtotalCents` (`ErrInvalidAmount`), and accumulates `total` in `*big.Int` so even multi-quintillion totals never overflow `int64`.
   - Rejects `discountCents > total` (`ErrDiscountExceedsTotal`); returns all zeros immediately if `total == 0 || discountCents == 0`.
   - Computes exact integer quotient & remainder via `QuoRem(discount * subtotal_i, total)`. Since $0 \le D \le T$, we have $0 \le q_i \le s_i \le \text{MaxInt64}$, so `quot.Int64()` is guaranteed exact.
   - Because each remainder satisfies $0 \le r_i < T$, the leftover penny count $L = D - \sum q_i = (\sum r_i)/T$ is strictly smaller than the number of lines with positive remainder $r_i > 0$. Every line receiving `+1` therefore had $r_i > 0 \implies q_i < s_i \implies q_i + 1 \le s_i$, mathematically guaranteeing the upper bound invariant!
   - Sorts indices with `slices.SortFunc` by descending remainder (`b.rem.Cmp(a.rem)`) and ascending index (`cmp.Compare(a.idx, b.idx)`), then awards `+1` to the top `leftover` entries.
2. **Hardened Binary Codec (`EncodeFrame` / `DecodeFrame`):**
   - Fixed 16-byte header `[magic 2B "OP"][version 1B = 1][kind 1B][seq 8B BE][len 4B BE]` + payload + 4-byte IEEE CRC32 BE over `header + payload` (protecting both metadata like `Kind`/`Seq`/`Len` and payload bytes against bit flips!).
   - `DecodeFrame` checks `payloadLen > MaxFramePayloadBytes` **before** converting `payloadLen` to `int` or checking `len(data) < totalLen`, preventing both 32-bit integer overflow and untrusted allocations, and copies the payload into a fresh slice so caller mutations to the backing read buffer cannot corrupt previously decoded frames.

---

## 3. Drill B Audit & Remediation Walkthrough (`drill_b_ai_audit.go`)

| # | Starter Defect | Why It Fails in Production | Remediation |
|---|---|---|---|
| 1 | `decodeLenient` broke out of the loop on `DecodeFrame` errors | Two completely corrupt streams decoded to `[]` and vacuously returned `Equal: true, err: nil` | Replaced with `decodeAllFramesStrict`, returning a contextual error immediately on any decode error |
| 2 | Only checked frame count and `Seq` | Silent payload corruption (e.g. `AmountCents: 1000` vs `999`) or wrong `Kind` passed replay validation! | Compared `Kind`, `Seq`, and exact `Payload` bytes (`bytes.Equal`) at every index plus extra/missing trailing frames |
| 3 | Stored mismatches in `map[string]string` and iterated over it | Go randomizes map iteration order, causing flaky snapshot tests and nondeterministic incident reports | Replaced with a plain `[]string` built in strict index order |
| 4 | Loop condition `for len(rem) >= 20` | Silently ignored 1–19 trailing garbage/truncated bytes appended to a log segment | Loop runs `for len(rem) > 0`; any leftover tail invokes `DecodeFrame` and fails closed with `ErrCorruptFrame` |

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go` – `m4.go`)

- **`m1.go` — Pure Truncation Without Largest-Remainder Distribution**
  - *Injected bug:* Computes `floor(discount * subtotal / total)` and returns without distributing leftover pennies.
  - *Production risk:* A $1.00 discount across three equal $1.00 items allocates `[33, 33, 33]` = 99 cents, silently losing pennies on every invoice and breaking general-ledger reconciliation.
  - *Killed by:* `TestAllocateDiscount_ConservesExactPennies`.
- **`m2.go` — Reversed Tie-Breaking (Highest Index Wins)**
  - *Injected bug:* Breaks equal-remainder ties using `cmp.Compare(b.idx, a.idx)` instead of `cmp.Compare(a.idx, b.idx)`.
  - *Production risk:* Causes cross-service divergence between invoice generator, tax engine, and refund allocator (allocates `[33, 33, 34]` instead of `[34, 33, 33]`).
  - *Killed by:* `TestAllocateDiscount_DeterministicLowestIndexTieBreak`.
- **`m3.go` — Missing CRC32 Checksum Verification**
  - *Injected bug:* `DecodeFrame` omits `gotCRC != wantCRC` verification.
  - *Production risk:* Silent disk/network bit-flips corrupt financial amounts or event sequences without detection during WAL replay.
  - *Killed by:* `TestDecodeFrame_DetectsSingleBitCorruption`.
- **`m4.go` — Missing `MaxFramePayloadBytes` Cap**
  - *Injected bug:* Neither `EncodeFrame` nor `DecodeFrame` enforces the 64 KiB payload ceiling (`ErrFrameTooLarge`).
  - *Production risk:* Unbounded frames bypass memory budgets and allow a single giant message to stall or OOM downstream replay workers.
  - *Killed by:* `TestFrameCodec_EnforcesMaxPayloadSize`.

---

## 5. Socratic Grilling Q&As

1. **Why is `sum(alloc) == discountCents` guaranteed to never push any line above its `SubtotalCents` under the Hamilton method?**
   <details><summary>Reveal Answer</summary>
   Each line's remainder satisfies $0 \le r_i < T$. If $k$ lines have strictly positive remainders ($r_i > 0$), then $\sum r_i < kT$, so the number of leftover pennies $L = (\sum r_i)/T$ satisfies $L \le k - 1 < k$. Thus every line awarded `+1` penny must have $r_i > 0$. A line whose base share already equals $s_i$ can only occur when $D = T$ (or $s_i = 0$), both of which have $r_i = 0$. Therefore every line receiving `+1` strictly satisfies $q_i < s_i$, so $q_i + 1 \le s_i$.
   </details>

2. **Why does `DecodeFrame` compute CRC32 over `header + payload` rather than `payload` alone?**
   <details><summary>Reveal Answer</summary>
   Protecting only the payload leaves `Kind`, `Seq`, `Version`, and `Length` unprotected against bit flips. A single flipped bit in `Seq` or `Kind` would silently replay a valid payload under the wrong event type or sequence number. Covering the entire header + payload ensures every single bit of the frame is integrity-checked.
   </details>

3. **Why must `DecodeFrame` copy `Payload` into a fresh slice instead of returning `data[16 : 16+payloadLen]`?**
   <details><summary>Reveal Answer</summary>
   Returning a sub-slice of `data` has two production hazards: (1) if the caller reuses a pooled read buffer for the next socket read, previously decoded `Frame.Payload` slices are silently overwritten; (2) holding onto one small 10-byte `Payload` pins an entire multi-megabyte backing stream buffer in memory, causing a subtle memory leak.
   </details>

4. **Why is checking `payloadLen > MaxFramePayloadBytes` BEFORE `totalLen := 16 + int(payloadLen) + 4` critical?**
   <details><summary>Reveal Answer</summary>
   On 32-bit architectures (or with unchecked arithmetic), adding `16 + 4` to a crafted `uint32` length like `0xFFFFFFF0` overflows and wraps around to a tiny positive integer, bypassing `len(data) < totalLen`! Capping `payloadLen <= 65536` first makes all subsequent arithmetic strictly bounded and prevents both integer overflow and untrusted heap allocation.
   </details>

5. **What makes a test "vacuous", and how did Drill B's starter demonstrate vacuous verification?**
   <details><summary>Reveal Answer</summary>
   A vacuous check passes not because the system satisfied the invariant, but because the check skipped evaluating the invariant (e.g. returning early on empty/errored input, or asserting only a weak proxy like frame count). Drill B's starter broke out of its decode loop on `DecodeFrame` errors, so feeding identical corrupt bytes to both sides produced two empty slices and proudly returned `Equal: true, err: nil`.
   </details>
