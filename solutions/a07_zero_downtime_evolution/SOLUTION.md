# Solution Walkthrough · Module A07 (`a07_zero_downtime_evolution`)

## 1. Mental Model: Why Schema Evolution Breaks Production

Schema migrations fail in production when engineers treat an event stream or database as a static snapshot rather than a **moving multi-version pipeline**. During any rolling upgrade:

- **Historical events** persisted months ago still live in `v1` format.
- **In-flight producers** on un-drained pods still emit `v2`.
- **New consumers** expect `v3` invariants (`money.cents`, `money.currency`, `shipping_tier`, `tenant_id`).
- **Canary producers** may already attach `v4` extension keys (`ai_routing_hint`, `promo_meta`) that `v3` consumers must pass through untouched instead of stripping.

Composable forward-only upcasters (`v1 -> v2 -> v3`), integer-exact decimal parsing, deep-cloned immutability, expand-contract adapters, and deterministic `encoding/json/v2` canonical encoding eliminate every one of these failure modes without downtime.

---

## 2. Drill A Step-by-Step Rationale (`drill_a_core.go`)

### 2.1 `UpcasterRegistry` (Monotonic Directed Chain + Cycle & Downgrade Guards)
- **Storage**: `edges map[string]map[int]upcastEdge` guarded by `sync.RWMutex`. Each `(eventType, fromVersion)` has at most one deterministic outgoing edge to a strictly higher `toVersion`.
- **Registration invariants**:
  - Reject empty `eventType` or `nil` func (`ErrMissingField`).
  - Reject `fromVersion < 1` (`ErrUnsupportedVersion`).
  - Reject `toVersion <= fromVersion` or duplicate `(eventType, fromVersion)` (`ErrUpcastCycle`). Enforcing strict monotonicity guarantees the registered graph is a DAG with zero cycles.
- **Execution invariants in `UpcastTo`**:
  - Reject downgrades (`env.SchemaVersion > targetVersion`) with `ErrUnsupportedVersion` — silent downgrading destroys newer fields or semantics.
  - Deep-clone `env` immediately (recursively cloning `map[string]any`, `[]any`, and `[]map[string]any`). Even on a same-version no-op (`env.SchemaVersion == targetVersion`), mutating the returned envelope can never corrupt the caller's map.
  - Loop `for cur.SchemaVersion < targetVersion`, looking up the next hop, rejecting missing hops or target overshoots (`edge.toVersion > targetVersion`) with `ErrUnsupportedVersion`, and maintaining a `visited` set so even a buggy custom `UpcasterFunc` that forgets to bump `SchemaVersion` is halted immediately with `ErrUpcastCycle`.

### 2.2 `ParseDecimalToCents` (Zero-Float Integer Currency Parser)
- Never pass monetary amounts through `float64`. Binary IEEE-754 cannot represent `0.29`, `19.99`, `18.95`, `2.30`, or `4.10` exactly; multiplying by `100` yields `.9999999999997...` and `int64(...)` silently truncates away 1 cent.
- Instead, scan for at most one `.`, split into `wholePart` (at least 1 ASCII digit) and optional `fracPart` (1 or 2 ASCII digits):
  - Parse `wholePart` digit-by-digit checking `dollars > (math.MaxInt64 - d) / 10`.
  - Parse `fracPart`: 1 digit multiplies by `10` (`"19.5"` -> `50` cents), 2 digits parse directly (`"19.95"` -> `95` cents).
  - Combine with final overflow guard `dollars > (math.MaxInt64 - cents) / 100`, supporting up to exact `math.MaxInt64` (`"92233720368547758.07"`).

### 2.3 `DefaultOrderRegistry` (`v1 -> v2 -> v3` Unknown-Key Preservation)
- Both `upcastOrderV1ToV2` and `upcastOrderV2ToV3` start with `out := cloneEnvelope(env)` and **modify only the evolved keys** in place on the clone (`delete` old keys, set new keys, apply missing defaults).
- Every unrecognized key (`loyalty_campaign`, `trace_hint`, `ai_routing_hint`, nested `promo_meta`) rides through untouched across any number of hops.
- `upcastOrderV2ToV3` accepts exact `int64`, `int`, `int32`, `uint`, `uint64`, and exact non-negative whole `float64` (produced when `encoding/json/v2` decodes JSON numbers into `map[string]any`) via `extractNonNegativeInt64`, normalizing them to `int64` inside `money.cents`.

### 2.4 `ExpandContractAdapter`
- `DualReadCustomerID` checks non-empty `"customer_id"` first and falls back to non-empty legacy `"customer"`, returning `ErrMissingField` only when neither exists.
- `DualWriteCustomerID` deep-clones the record (handling `nil` safely) and writes **both** `"customer_id"` and `"customer"`, supporting zero-downtime dual-write during the expand phase without mutating caller state.

---

## 3. Drill B Step-by-Step Rationale (`drill_b_ai_audit.go`)

The AI-generated starter had 4 compounding defects:
1. **`float64` truncation**: `int64(f * 100)` silently lost 1 cent on `"19.99"`, `"0.29"`, `"18.95"`, `"2.30"`, `"4.10"`.
2. **Allow-list map reconstruction**: Rebuilding `clean := map[string]any{"order_id": ..., "money": ...}` on `v2 -> v3` erased `"tenant_id"`, `"loyalty_campaign"`, `"trace_hint"`, and any future `v4` fields.
3. **Broken single-hop control flow**: Handling `SchemaVersion == 1` with `continue` left `v1` events stuck at `v2` when `targetVersion == 3`, and completely omitted downgrade rejection.
4. **In-place mutation & non-deterministic JSON**: Mutated decoded payloads directly, dropped `"tenant_id": "default"`, and called `json.Marshal(out)` without `json.Deterministic(true)` (letting randomized Go map iteration produce unstable bytes).

The reference `MigrateEventsJSON` deletes all duplicated ad-hoc logic and composes:
1. `json.Unmarshal(raw, &events)` via Go 1.27 `encoding/json/v2`.
2. `DefaultOrderRegistry().UpcastTo(ev, targetVersion)` for `"order.created"` events (deep-cloning non-order events untouched).
3. `json.Marshal(migrated, json.Deterministic(true))` so nested maps sort keys lexicographically for canonical byte-for-byte determinism.

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go` – `m4.go`)

| Mutant | Injected Defect | Why It Happens in Real Code | Killed By (`learner_test.go`) |
|---|---|---|---|
| **`m1.go`** | `UpcastTo` executes at most **one** hop (`if` instead of `for`), stopping `v1 -> v3` at `v2`. | Developers test `v1 -> v2` and `v2 -> v3` individually and forget to test transitive multi-hop composition. | `TestLearner_MultiHopUpcastChainingAndDowngradeGuard` asserts `UpcastTo(v1, 3)` reaches `SchemaVersion == 3` with `money`. |
| **`m2.go`** | `ParseDecimalToCents` uses `strconv.ParseFloat` + `int64(f * 100)`. | "Quick" AI or junior conversions test `"10.00"` or `"19.50"` (exact powers of two in binary) and miss `"0.29"`/`"19.99"`/`"1.234"`. | `TestLearner_ParseDecimalToCentsExactIntegerMath` tests `"0.29"`, `"2.30"`, `"4.10"`, `"18.95"`, `"19.99"`, and rejects `"1.234"`. |
| **`m3.go`** | `v1 -> v2` builds a fresh `map[string]any` copying only known keys. | Struct-based or allow-list mappers silently strip forward-compatible extension fields during rolling upgrades. | `TestLearner_UpcasterPreservesUnknownForwardCompatFields` asserts `loyalty_campaign`, `trace_hint`, and nested `promo_meta` survive `v1 -> v2` and `v1 -> v3`. |
| **`m4.go`** | `DualReadCustomerID` checks only `"customer_id"`, ignoring legacy `"customer"`. | Prematurely contracting reads before legacy writers/rows are drained breaks live traffic during rollout. | `TestLearner_ExpandContractDualReadFallbackAndDualWrite` passes a legacy-only record `{"customer": "cust-legacy-42"}`. |

---

## 5. Socratic Grilling Q&As

### Q1: Why shouldn't an upcaster chain allow `v3 -> v2` downgrades automatically when an old consumer asks for `v2`?
<details><summary>Reveal Answer</summary>

Downgrades are **lossy and semantically dangerous**. For example, `v3` introduces `shipping_tier` and structured `money`, and future versions may add split-payment or multi-currency line items that have no lossless `v2` representation. Silently dropping or flattening fields corrupts downstream accounting. Returning `ErrUnsupportedVersion` forces explicit compatibility boundaries (upgrade consumers first or maintain explicit versioned projections).

</details>

### Q2: Why does `int64(f * 100)` fail on `"0.29"` and `"19.99"` even though `float64` has 53 bits of significand precision?
<details><summary>Reveal Answer</summary>

Because `0.29` and `19.99` are **repeating fractions in base-2** (just as `1/3` repeats in base-10). The closest IEEE-754 `float64` to `0.29` is slightly *below* `0.29` (`0.28999999999999998001...`), so multiplying by `100` produces `28.9999999999999964...`. Go's `int64(...)` conversion **truncates toward zero**, silently turning 29 cents into 28 cents. Even `math.Round(f * 100)` still loses precision above $2^{53}$ cents (~$90 trillion) and accepts garbage syntax like `"1e2"` or `"1.234"`. Integer-only parsing avoids every IEEE-754 hazard.

</details>

### Q3: Why must `UpcastTo` deep-clone `env.Payload` even when `env.SchemaVersion == targetVersion`?
<details><summary>Reveal Answer</summary>

Go maps and slices are reference descriptors. If `UpcastTo` returns the caller's original map on a same-version fast path (or shallow-copies only top-level keys), any downstream mutation — e.g., enriching `promo_meta` or modifying a slice tag — silently mutates the caller's cached or concurrently-shared event envelope, causing spooky data races and corrupted replays. Always deep-clone at the boundary.

</details>

### Q4: How do you safely remove the legacy `"customer"` field in production after shipping `ExpandContractAdapter`?
<details><summary>Reveal Answer</summary>

Follow the 4-step **Expand -> Backfill -> Switch -> Contract** sequence:
1. **Expand**: Deploy readers with `DualReadCustomerID` (`customer_id` with fallback to `customer`) and writers with `DualWriteCustomerID` (writing both).
2. **Backfill**: Run an idempotent background job populating `"customer_id"` for all historical records that only have `"customer"`.
3. **Verify & Switch**: Confirm zero records lack `"customer_id"` and zero old code versions still read `"customer"`; switch writers to write only `"customer_id"` and remove fallback reads.
4. **Contract**: Drop the legacy `"customer"` column/field in a final release once rollback to legacy readers is no longer needed.

</details>

### Q5: Why does `encoding/json/v2` require `json.Deterministic(true)` for canonical event bytes, and what else does `json/v2` protect against compared to `encoding/json` v1?
<details><summary>Reveal Answer</summary>

Go randomizes map iteration order on every run. Without `json.Deterministic(true)`, marshaling `map[string]any` payloads produces different byte sequences across invocations — breaking content hashing, golden tests, idempotency digests, and event deduplication. In addition, `encoding/json/v2` enforces stricter RFC 7493 defaults: it rejects **duplicate object keys**, rejects **invalid UTF-8** instead of silently substituting `U+FFFD`, and uses **strict case-sensitive** struct field matching by default.

</details>
