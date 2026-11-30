# Module A01 — Spec-First Contracts, Go 1.27 `encoding/json/v2` & Deterministic Canonicalization

**Package:** `a01spec`  
**Domain:** OrderPulse command intake & batch quote parser  
**Core Theme:** Fail-closed parsing, opaque monetary value types, zero-float arithmetic, and deterministic cryptographic fingerprinting.

---

## Why This Module Matters in the Agentic Era

When coding agents generate intake parsers or data mappers, they routinely default to permissive legacy patterns:
- Ignoring unknown JSON fields (allowing schema drift or silent privilege/price parameter injection),
- Silently accepting duplicate JSON object keys (enabling parser-differential exploits between gateway and backend),
- Using `float64` for money (`int64(19.99 * 100) == 1998`, `int64(0.29 * 100) == 28`, and precision collapse above $2^{53}$ cents),
- Skipping invalid records in a batch (`continue`) instead of failing closed, and
- Producing nondeterministic output ordering or unstable content hashes.

Go 1.27 stabilizes `encoding/json/v2` directly in the standard library with strict defaults: duplicate object member names, invalid UTF-8 sequences, and case-mismatched struct tags are rejected out of the box, while `json.RejectUnknownMembers(true)` and `json.Deterministic(true)` make strict schemas and stable canonicalization first-class primitives.

---

## Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`)

**Mode:** AI OFF — implement from specification alone.

### Sentinel Errors
All errors below are part of the public contract (`errors.Is` compatible):
- `ErrNotImplemented`
- `ErrInvalidJSON`
- `ErrBlankField`
- `ErrInvalidCurrency`
- `ErrInvalidQuantity`
- `ErrMixedCurrency`
- `ErrMoneyOverflow`
- `ErrEmptyLines`
- `ErrBlankTag`

### 1. Opaque `Money` Value Type
`Money` holds unexported `cents int64` and `currency string` so callers cannot construct invalid money bypassing validation:
- `NewMoney(cents int64, currency string) (Money, error)`
  - Trims outer whitespace from `currency` and normalizes to uppercase ASCII.
  - Currency must be **exactly 3 ASCII letters (`A`–`Z`)**; reject Unicode letters, digits, symbols, or wrong lengths with `ErrInvalidCurrency`.
  - `cents` must be `>= 0`; reject negative values with a non-nil error.
- `Cents() int64` and `Currency() string` accessors.
- `Add(other Money) (Money, error)`
  - Rejects uninitialized/invalid currency (`ErrInvalidCurrency`).
  - Rejects currency mismatch (`ErrMixedCurrency`).
  - Rejects signed `int64` addition overflow (`ErrMoneyOverflow`).
- `Mul(qty int64) (Money, error)`
  - Rejects uninitialized/invalid currency (`ErrInvalidCurrency`).
  - Rejects `qty <= 0` (`ErrInvalidQuantity`).
  - Rejects signed `int64` multiplication overflow (`ErrMoneyOverflow`). Note: `0 * math.MaxInt64 == 0` does **not** overflow.

### 2. `OrderLine`, `OrderCommand` & `ParseOrderCommand`
Wire JSON schema accepted by `ParseOrderCommand(raw []byte) (OrderCommand, error)`:

```json
{
  "order_id": "ord-123",
  "tenant_id": "Acme",
  "lines": [
    {
      "sku": "WIDGET-1",
      "quantity": 2,
      "unit_price_cents": 1250,
      "currency": "usd"
    }
  ],
  "tags": ["rush", "vip"]
}
```

Contract rules:
1. Must parse using **`encoding/json/v2`** with `json.RejectUnknownMembers(true)`. Reject non-objects (`null`, arrays, empty input), unknown fields (top-level or nested), duplicate JSON keys, case-mismatched keys, and invalid UTF-8 bytes with `ErrInvalidJSON`.
2. Trim `order_id`, `tenant_id`, and each line's `sku`; reject any blank value with `ErrBlankField`.
3. Normalize `TenantID` to trimmed **lowercase**.
4. Reject empty `lines` with `ErrEmptyLines`.
5. Each line must have `quantity > 0` (`ErrInvalidQuantity`), `unit_price_cents >= 0`, and a valid 3-letter ASCII currency normalized to uppercase (`ErrInvalidCurrency`).
6. All lines in an order must share the same currency (`ErrMixedCurrency`), and the aggregate total must not overflow `int64` (`ErrMoneyOverflow`).
7. Trim each tag; reject any blank tag with `ErrBlankTag`; **sort ascending and deduplicate** `Tags`.
8. `OrderCommand.Total() (Money, error)` computes the exact checked sum of `UnitPrice * Quantity` across all lines.
9. `OrderCommand.CanonicalJSON() ([]byte, error)` serializes the normalized command deterministically using `encoding/json/v2` with `json.Deterministic(true)` into canonical wire JSON that round-trips cleanly through `ParseOrderCommand`.
10. `OrderCommand.Fingerprint() (string, error)` returns the lowercase 64-character hex SHA-256 digest of `CanonicalJSON()`.

### 3. Adversarial Learner Tests (`learner_test.go`)
Write at least **4** `Test*` functions (do not prefix with `TestAcceptance` or `TestRuntime`) that pass on your implementation and catch all subtle contract regressions:
- Unknown JSON field rejection (top-level and nested)
- Mixed-currency rejection (`Money.Add` and multi-line `ParseOrderCommand`)
- Tag sorting + deduplication and canonical `Fingerprint()` equivalence
- Signed `int64` overflow protection (`Money.Add`, `Money.Mul`, and `ParseOrderCommand`)

---

## Drill B — Spec-First Agentic Audit (`drill_b_ai_audit.go`)

**Mode:** AI ON — audit and harden the starter implementation of `ParseBatchQuotes(raw []byte) ([]QuoteSummary, error)`.

### Wire Schema
```json
{
  "quotes": [
    {
      "quote_id": "q-100",
      "tenant_id": "Acme",
      "items": [
        {
          "sku": "A1",
          "quantity": 3,
          "unit_price_decimal": "19.99",
          "currency": "usd"
        }
      ]
    }
  ]
}
```

### Contract Rules
1. Replace legacy `encoding/json` with Go 1.27 `encoding/json/v2` + `json.RejectUnknownMembers(true)`.
2. Parse `unit_price_decimal` with **exact integer arithmetic** (ZERO `float32`/`float64` or `strconv.ParseFloat`!). Accept unsigned decimals with 0, 1, or 2 fractional digits (e.g. `"15"`, `"4.5"`, `"19.99"`, `"0.29"`, `"90071992547409.93"`); reject negative signs, sub-cent precision (`"1.005"`), missing integer digits (`".50"`), trailing dots (`"19."`), non-digits, and `int64` overflow.
3. **Fail closed** on any defect anywhere in the batch: empty `quotes`, empty `items`, blank `quote_id`/`tenant_id`/`sku`, duplicate `quote_id` in the batch, invalid quantity/currency/decimal, mixed currencies within a quote (`ErrMixedCurrency`), or arithmetic overflow (`ErrMoneyOverflow`). Never `continue` past an invalid quote!
4. Normalize `QuoteID` (trimmed), `TenantID` (trimmed lowercase), and `Currency` (trimmed uppercase).
5. Return `[]QuoteSummary` deterministically **sorted by `QuoteID` ascending**.

---

## Static & Runtime Gate Checks (Gate 5)
- Both `drill_a_core.go` and `drill_b_ai_audit.go` MUST import `"encoding/json/v2"`, MUST NOT import legacy `"encoding/json"`, and MUST contain zero `float32`, `float64`, or `ParseFloat` identifiers.
- Both `ParseOrderCommand` and `ParseBatchQuotes` must strictly reject duplicate JSON keys and invalid UTF-8 bytes.

---

## Running Verification

```powershell
# Format your edits
gofmt -w modules\a01_spec_contracts

# Run the full 5-stage isolated evaluation gate
.\go.ps1 -Module a01
# or directly:
python scripts/eval_module.py a01
```
