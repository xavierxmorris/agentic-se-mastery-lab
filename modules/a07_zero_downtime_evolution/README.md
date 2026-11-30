# Module A07 · Zero-Downtime Schema Evolution (`a07evolution`)

> **Theme**: Versioned Event Envelopes, Composable Upcasters & Expand-Contract Schema Migrations  
> **Domain**: **OrderPulse** evolving persisted order events (`v1 -> v2 -> v3`) across live rolling deployments with zero downtime, zero penny drift, and zero dropped forward-compatible fields.  
> **Toolchain**: Go 1.27 standard library only (`encoding/json/v2`, `errors`, `math`, `sync`) — zero third-party dependencies.

---

## 1. Mental Model

In distributed event-driven systems, you **cannot stop the world** to migrate historical events or upgrade every producer and consumer simultaneously. During a rolling deployment, `v1` events sitting in Kafka/event stores, `v2` producers draining old pods, `v3` consumers running new code, and canary `v4` writers attaching new extension keys all coexist in the same stream.

Three patterns make evolution safe under zero-downtime constraints:

1. **Composable Forward-Only Upcasters (`v1 -> v2 -> v3`)**:
   - Instead of writing $O(N^2)$ pairwise converters, register strictly increasing single-version hops (`1 -> 2`, `2 -> 3`).
   - `UpcastTo(env, target)` chains registered hops deterministically, **deep-clones** inputs so callers never observe aliased map mutation, **refuses silent downgrades** (`ErrUnsupportedVersion`), and guards against loops (`ErrUpcastCycle`).
2. **Exact Integer Money Parsing & Unknown-Key Preservation**:
   - Floating-point currency math (`int64(f * 100)`) silently loses cents on IEEE-754 binary representations (`0.29 * 100 == 28.999999999999996`, `19.99 * 100 == 1998.9999999999998`, `18.95 * 100 == 1894.9999999999998`). Parse decimal strings digit-by-digit into `int64` cents with explicit overflow checks.
   - Never rebuild event payloads from an allow-list of known keys! Cloning the payload map and mutating only evolved fields preserves unknown forward-compatible extension keys (e.g., `"loyalty_campaign"`, `"ai_routing_hint"`, `"promo_meta"`) emitted by newer producers.
3. **Expand-Contract Field Transitions**:
   - Renaming `"customer"` -> `"customer_id"` in place breaks rolling readers/writers.
   - During the **Expand** phase, writers emit **both** `"customer_id"` and `"customer"` (`DualWriteCustomerID`), while readers prefer `"customer_id"` and fall back to legacy `"customer"` (`DualReadCustomerID`). Only after backfill + full rollout completes do you **Contract** by removing the legacy field.

---

## 2. File Map & Evaluation Rules

| File | Mode | Purpose |
|---|---|---|
| `drill_a_core.go` | **Drill A (Cold-Turkey Core, AI OFF)** | Implement `UpcasterRegistry`, `ParseDecimalToCents`, `DefaultOrderRegistry`, and `ExpandContractAdapter`. |
| `learner_test.go` | **Drill A (Adversarial Suite)** | Write `>= 4` `Test*` tests that prove invariants and kill 4/4 seeded mutants (`m1`–`m4`). |
| `drill_b_ai_audit.go` | **Drill B (Agentic Audit, AI ON)** | Audit & fix the flawed AI-generated `MigrateEventsJSON` using `DefaultOrderRegistry()` and `encoding/json/v2` `json.Deterministic(true)`. |
| `acceptance_a_test.go` | Frozen Oracle | Do not edit. Verifies Drill A contracts. |
| `acceptance_b_test.go` | Frozen Oracle | Do not edit. Verifies Drill B contracts. |
| `runtime_check_test.go` | Frozen Oracle | Do not edit. Runs a 50-vector golden precision matrix, future-field compatibility matrix, immutability checks, and deterministic canonical byte checks. |
| `seeded_bugs/m1.go..m4.go` | Frozen Mutants | Do not edit. Behavioral mutants swapped in during Gate 4. |

---

## 3. Drill A Specification (`drill_a_core.go`)

### Sentinel Errors
- `ErrNotImplemented`
- `ErrUnsupportedVersion`
- `ErrUpcastCycle`
- `ErrInvalidDecimal`
- `ErrMissingField`

### Types & Functions

1. **`EventEnvelope`**:
   ```go
   type EventEnvelope struct {
       EventType     string         `json:"event_type"`
       SchemaVersion int            `json:"schema_version"`
       Payload       map[string]any `json:"payload"`
   }
   ```
2. **`UpcasterRegistry`**:
   - `NewUpcasterRegistry() *UpcasterRegistry`
   - `Register(eventType string, fromVersion, toVersion int, fn UpcasterFunc) error`:
     - Reject empty `eventType` or nil `fn` with `ErrMissingField`.
     - Reject `fromVersion < 1` with `ErrUnsupportedVersion`.
     - Reject `toVersion <= fromVersion` or duplicate `(eventType, fromVersion)` edges with `ErrUpcastCycle`.
   - `UpcastTo(env EventEnvelope, targetVersion int) (EventEnvelope, error)`:
     - Reject non-positive versions or downgrade (`env.SchemaVersion > targetVersion`) with `ErrUnsupportedVersion`.
     - If `env.SchemaVersion == targetVersion`, return a deep-cloned envelope unchanged.
     - Chain registered hops deterministically until `targetVersion`, passing cloned payloads so caller input maps (and nested maps/slices) are never mutated.
     - Return `ErrUnsupportedVersion` if a hop is missing or overshoots `targetVersion`.
     - Return `ErrUpcastCycle` if a custom upcaster fails to strictly advance `SchemaVersion` or revisits a version.
3. **`ParseDecimalToCents(s string) (int64, error)`**:
   - Exact pure-integer parser (ZERO `float64`!).
   - Examples: `"19.95" -> 1995`, `"0.29" -> 29`, `"100" -> 10000`, `"19.5" -> 1950`, `"92233720368547758.07" -> math.MaxInt64`.
   - Rejects blank strings, signs (`-`, `+`), `>2` fractional digits, missing whole/fractional digits around `.`, non-digits, spaces, and `int64` overflow with `ErrInvalidDecimal`.
4. **`DefaultOrderRegistry() *UpcasterRegistry`**:
   - Pre-wires `"order.created"`:
     - `v1 -> v2`: reads string `"amount_dollars"` via `ParseDecimalToCents` -> sets `"amount_cents"` (`int64`), defaults `"currency": "USD"` and `"tenant_id": "default"` if absent/empty, deletes `"amount_dollars"`, **preserves all unknown extension keys**.
     - `v2 -> v3`: reads `"amount_cents"` (accepting integer types and exact non-negative whole `float64` from JSON decoding) + non-empty string `"currency"` -> sets `"money": map[string]any{"cents": cents, "currency": currency}`, defaults `"shipping_tier": "standard"` if absent/empty, deletes `"amount_cents"` & `"currency"`, **preserves all unknown extension keys**.
5. **`ExpandContractAdapter`**:
   - `DualReadCustomerID(rec map[string]any) (string, error)`: returns non-empty `"customer_id"`, else falls back to non-empty `"customer"`, else `ErrMissingField`.
   - `DualWriteCustomerID(rec map[string]any, id string) map[string]any`: returns a deep-cloned map setting **both** `"customer_id"` and `"customer"` to `id` without mutating `rec`.

---

## 4. Drill B Specification (`drill_b_ai_audit.go`)

Audit `MigrateEventsJSON(raw []byte, targetVersion int) ([]byte, error)`. The starter was written by a hurried coding agent and ships **4 real production defects**:

1. Converts `"amount_dollars"` through `strconv.ParseFloat` and `int64(f * 100)` — silently shaving 1 cent off `"19.99"`, `"0.29"`, `"18.95"`, `"2.30"`, and `"4.10"`.
2. Rebuilds a fresh map on `v2 -> v3` containing only known keys — silently deleting forward-compatible fields like `"loyalty_campaign"`, `"trace_hint"`, and `"tenant_id"`.
3. Stops `v1` events at `v2` instead of chaining `v1 -> v2 -> v3` (and fails to guard against downgrades).
4. Mutates decoded maps in place, omits the `"tenant_id": "default"` fallback, and marshals without `json.Deterministic(true)`.

Refactor `MigrateEventsJSON` to delegate `"order.created"` events to `DefaultOrderRegistry().UpcastTo(ev, targetVersion)`, preserve non-order events intact, and encode with Go 1.27's `encoding/json/v2` `json.Marshal(migrated, json.Deterministic(true))`.

---

## 5. Verification Commands

Run the 5-stage automated evaluation gate from the repository root:

```powershell
.\go.ps1 -Module a07
# or directly:
python scripts/eval_module.py a07
```

All 5 gates must pass:
1. Hygiene, `gofmt`, `go vet`, and anti-cheat checks
2. Compilation & `>= 4` passing adversarial tests in `learner_test.go`
3. Frozen Acceptance Oracle (`TestAcceptanceA_*` + `TestAcceptanceB_*`)
4. 100% Seeded-Mutant Kill Rate (`m1`–`m4` killed behaviorally by `learner_test.go`)
5. Runtime Invariants (`TestRuntime_*`: 50-vector golden precision matrix, unknown-key forward compatibility, deep immutability, and canonical deterministic JSON bytes)
