# Module A01 Solution Guide — Spec-First Contracts, `encoding/json/v2` & Deterministic Canonicalization

---

## 1. Mental Model

Financial intake boundaries are **security and determinism boundaries**, not convenience wrappers. Four invariants govern every production command parser:

1. **Parse, Don't Validate Later (Opaque Value Types):** `Money` hides `cents` and `currency` behind unexported fields and a validating constructor `NewMoney`. Once constructed, downstream code cannot silently fabricate negative cents, lowercase/4-letter currencies, or accidentally add raw `int64` amounts across currencies.
2. **Zero Floating-Point Monetary Representation:** IEEE-754 `float64` has only 53 bits of significand precision and cannot represent base-10 fractions like `0.29` or `19.99` exactly. Casting `int64(19.99 * 100)` yields `1998`; even `math.Round` silently loses pennies above $2^{53}$ cents (`90071992547409.93` collapses to `9007199254740992`) and silently rounds invalid 3-decimal inputs like `"1.005"`. Pure integer parsing (`dollars*100 + fracCents`) with overflow guards before every multiply/add is both exact and total across the entire `int64` range.
3. **Eliminate Parser Differentials with Go 1.27 `encoding/json/v2`:** Legacy `encoding/json` (v1) accepts duplicate keys (last-write-wins), replaces invalid UTF-8 with `U+FFFD`, matches field names case-insensitively, and silently drops unknown fields. An attacker sending `{"tenant_id":"victim","tenant_id":"attacker"}` can pass an edge proxy that reads the first key while Go v1 executes against the second! Go 1.27 `encoding/json/v2` rejects duplicate keys, invalid UTF-8, and case mismatches by default; pairing it with `json.RejectUnknownMembers(true)` closes the final ambiguity vector.
4. **Canonical Representation Enables Idempotent Fingerprinting:** Two semantically identical commands differing only in whitespace, field order, `tenant_id` casing, currency casing, or duplicate/unsorted tags must produce byte-identical `CanonicalJSON()` and identical SHA-256 `Fingerprint()` values. Using a dedicated canonical wire struct marshaled with `json.Deterministic(true)` guarantees exact 64-bit integers and repeatable bytes across runs.

---

## 2. Drill A Step-by-Step Rationale (`drill_a_core.go`)

1. **Strict ASCII Currency Normalization (`normalizeCurrency`):** Checking `len(trimmed) == 3` and explicit ASCII byte ranges (`'A'..'Z'`, `'a'..'z'`) avoids Unicode pitfalls (`strings.ToUpper` on multi-byte runes or `unicode.IsLetter('Ä')`).
2. **Overflow-Safe `Money.Add` and `Money.Mul`:**
   - Guard both operands have valid initialized currencies (catches zero-value `Money{}`).
   - Reject `m.currency != other.currency` with `ErrMixedCurrency` **inside `Money.Add`**, so neither direct callers nor `OrderCommand.Total()` can ever mix currencies.
   - Addition overflow check: `other.cents > math.MaxInt64 - m.cents` (safe because both are non-negative).
   - Multiplication overflow check: `m.cents > 0 && qty > math.MaxInt64 / m.cents` (safe against division by zero when `m.cents == 0` and exact at `math.MaxInt64`).
3. **Strict JSON Intake (`ParseOrderCommand`):**
   - Reject non-object inputs (`trimmed[0] != '{'`) before unmarshaling so `null` cannot silently leave the wire struct zero-valued and return the wrong sentinel error.
   - Call `json.Unmarshal(trimmed, &wire, json.RejectUnknownMembers(true))` and wrap any error with `ErrInvalidJSON`.
   - Trim & validate every string field, normalize `TenantID` to lowercase, build each line's `Money` via `NewMoney`, normalize `Tags` via `normalizeTags` (`strings.TrimSpace` -> reject blank -> `slices.Sort` -> `slices.Compact`), and invoke `cmd.Total()` so mixed currency and overflow are rejected immediately at intake.
4. **Canonicalization & Hashing (`CanonicalJSON` & `Fingerprint`):**
   - Re-validates & normalizes fields (so even manually constructed `OrderCommand` structs canonicalize safely), builds `canonicalOrderCommand` with fixed field order, and marshals with `json.Marshal(payload, json.Deterministic(true))`.
   - `Fingerprint()` hashes `CanonicalJSON()` with `crypto/sha256` and returns lowercase hex (`hex.EncodeToString`). Because the canonical wire schema matches `ParseOrderCommand`, `ParseOrderCommand(cmd.CanonicalJSON())` round-trips idempotently.

---

## 3. Drill B Audit & Remediation Walkthrough (`drill_b_ai_audit.go`)

The starter AI implementation contained **4 production defects**:

| # | Starter Defect | Production Failure Mode | Remediation |
|---|---|---|---|
| 1 | Legacy `"encoding/json"` without strict options | Silently accepted unknown fields, duplicate keys, case-mismatched keys, and invalid UTF-8 bytes | Switched to Go 1.27 `"encoding/json/v2"` with `json.RejectUnknownMembers(true)` and top-level object check |
| 2 | `strconv.ParseFloat` + `int64(priceFloat * 100)` | Truncated `"19.99"` -> `1998`, `"0.29"` -> `28`, corrupted amounts above $2^{53}$ cents, and silently rounded `"1.005"` | Replaced with pure integer `parseDecimalCents` supporting 0–2 fractional digits and pre-multiply `int64` overflow checks |
| 3 | Silent `continue` on invalid quotes/items & skipped currency/overflow checks | Dropped corrupt quotes silently, mixed USD and EUR into one total, and wrapped on overflow | Fail-closed validation across every quote/item; delegated line multiplication & summation to `NewMoney`, `Mul`, and `Add`; rejected empty batches and duplicate `quote_id`s |
| 4 | Returned raw input order | Nondeterministic diffs and flaky downstream pagination/caching | Sorted `[]QuoteSummary` ascending by `QuoteID` using `slices.SortFunc` + `cmp.Compare` |

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go` – `m4.go`)

- **`m1.go` — Missing `json.RejectUnknownMembers(true)`**
  - *Injected bug:* Calls `json.Unmarshal(trimmed, &wire)` without `json.RejectUnknownMembers(true)`.
  - *Production risk:* Callers or attackers passing typoed fields (`"unit_price"` instead of `"unit_price_cents"`) or injected fields (`"override_total": 0`) are silently accepted.
  - *Killed by:* `TestParseOrderCommand_RejectsUnknownFields` (tests both top-level and nested unknown keys).
- **`m2.go` — Omitted Mixed-Currency Check in `Money.Add`**
  - *Injected bug:* Removes `if m.currency != other.currency` inside `Money.Add`.
  - *Production risk:* Multi-line orders mixing `USD` and `EUR` silently add numeric cents under the first line's currency, causing direct accounting corruption.
  - *Killed by:* `TestOrderCommand_RejectsMixedCurrency` (tests both `Money.Add` and multi-line `ParseOrderCommand`).
- **`m3.go` — Tag Sorting Without Deduplication**
  - *Injected bug:* `normalizeTags` calls `slices.Sort(out)` but drops `slices.Compact(out)`.
  - *Production risk:* Retries or clients sending `["vip", "rush", "vip"]` generate a different `Fingerprint()` than `["rush", "vip"]`, defeating idempotency deduplication keys!
  - *Killed by:* `TestOrderCommand_CanonicalTagsDeduplicationAndFingerprint`.
- **`m4.go` — Missing `int64` Overflow Checks in `Money.Add` / `Money.Mul`**
  - *Injected bug:* Performs unchecked `m.cents + other.cents` and `m.cents * qty`.
  - *Production risk:* Adversarial quantities or prices wrap `int64` into negative totals, enabling free/credit-generating orders.
  - *Killed by:* `TestMoneyAndOrder_OverflowProtection`.

---

## 5. Socratic Grilling Q&As

1. **Why is Go 1.27's `encoding/json/v2` default rejection of duplicate keys a security control rather than just a linter nicety?**
   <details><summary>Reveal Answer</summary>
   RFC 8259 leaves duplicate JSON object member handling undefined. In a multi-service pipeline, an API gateway written in Python, Java, or a custom parser may inspect the first occurrence of `"tenant_id"` or `"role"` for authorization while a Go v1 backend uses last-write-wins. That parser differential allows an attacker to authorize as tenant A and execute mutations against tenant B. Rejecting duplicate keys unconditionally eliminates the entire ambiguity class.
   </details>

2. **Even if someone replaces `int64(f * 100)` with `int64(math.Round(f * 100))`, why is `float64` still unacceptable for parsing `"unit_price_decimal"`?**
   <details><summary>Reveal Answer</summary>
   Two reasons: (1) IEEE-754 `float64` has only 53 bits of precision, so integers above 9,007,199,254,740,992 (around $90 trillion in cents, or large sub-unit ledgers/crypto units) cannot represent consecutive integers—`"90071992547409.93"` silently rounds to `9007199254740992`; (2) `math.Round` silently accepts and rounds illegal 3-decimal-place inputs like `"1.005"` instead of failing closed on sub-cent precision violations.
   </details>

3. **Why did we enforce `trimmed[0] == '{'` before calling `json.Unmarshal` into a struct?**
   <details><summary>Reveal Answer</summary>
   In Go JSON unmarshaling, top-level JSON `null` into a struct is a no-op returning `nil` error, leaving every field at its zero value. Without rejecting non-object roots up front, `ParseOrderCommand([]byte("null"))` would bypass `ErrInvalidJSON` and fail later with `ErrBlankField`, masking a malformed protocol payload as a domain validation error.
   </details>

4. **Why does `jsontext.Value.Canonicalize()` carry a warning for 64-bit integers, and how does our `CanonicalJSON()` avoid it?**
   <details><summary>Reveal Answer</summary>
   RFC 8785 (JCS) defines JSON numbers as IEEE-754 doubles, so `jsontext.Value.Canonicalize()` defaults to `CanonicalizeRawInts(true)`, which loses precision on integers beyond $\pm 2^{53}$. Marshaling a strongly typed canonical struct with `json.Marshal(payload, json.Deterministic(true))` formats `int64` values verbatim up to `math.MaxInt64` while keeping field ordering and compact encoding 100% deterministic.
   </details>

5. **Why does `Money` keep `cents` and `currency` unexported instead of exporting them with a `Validate()` method?**
   <details><summary>Reveal Answer</summary>
   Exported struct fields allow any caller—or coding agent—to construct `Money{Cents: -500, Currency: "usd"}` and forget to call `Validate()`. Keeping fields unexported makes invalid states unrepresentable for values built through `NewMoney`, while defensive currency checks inside `Add`/`Mul` also safely catch Go's unavoidable zero value `Money{}`.
   </details>
