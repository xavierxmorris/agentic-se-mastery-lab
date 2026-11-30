# Module A04 — Idempotency Ledgers, Single-Flight Coalescing, CAS & Monotonic Fencing Tokens

**Package:** `a04idempotency`  
**Domain:** OrderPulse payment capture idempotency store & fenced state machine  
**Go 1.27 Stdlib Focus:** `sync.Mutex`/`sync.RWMutex`, channel-based single-flight coalescing, `bytes.Clone`, `encoding/json`, `sync/atomic`

---

## Why This Matters in Production

In distributed payment systems, **at-least-once delivery is unavoidable**: load balancers time out, mobile clients retry, and message brokers redeliver. Simultaneously, **GC pauses and network partitions create zombie workers** whose leases have already been reassigned to another node.

Without two orthogonal safety layers, you get double charges and silent state corruption:

1. **Tenant-Scoped Idempotency Ledger + Single-Flight Coalescing (`IdempotencyStore`):**
   - Guarantees an operation executes **at most once** per `(tenantID, key)` on success — even when 32 retries arrive in the exact same millisecond.
   - Detects key misuse when a client reuses an idempotency key with a different `payloadHash` (`ErrIdempotencyConflict`).
   - Never caches transient errors permanently so retries recover after upstream blips.
   - Returns **defensive copies** (`bytes.Clone`) so caller slice mutations never corrupt cached responses.
2. **Monotonic Fencing Tokens + Optimistic CAS (`FencedOrderStore`):**
   - Every lease acquisition increments a strictly monotonic fencing token (`1, 2, 3, ...`).
   - Storage rejects any write with `fenceToken == 0 || fenceToken < CurrentFence` (`ErrStaleFence`), neutralizing zombie workers even when `expectedVersion` still matches.
   - Optimistic compare-and-swap (`expectedVersion == Version`) rejects lost updates (`ErrVersionConflict`).

---

## Module Architecture & Files

| File | Role | Mode |
| --- | --- | --- |
| `drill_a_core.go` | Implement `IdempotencyStore` and `FencedOrderStore` | **Drill A (Cold-Turkey / AI OFF)** |
| `learner_test.go` | Write ≥ 4 adversarial tests that kill mutants `m1`–`m4` | **Drill A (Cold-Turkey / AI OFF)** |
| `drill_b_ai_audit.go` | Audit & repair flawed AI-generated `PaymentCoordinator` | **Drill B (AI Audit / AI ON)** |
| `acceptance_a_test.go` | Frozen oracle for Drill A *(do not edit)* | Gate 3 |
| `acceptance_b_test.go` | Frozen oracle for Drill B *(do not edit)* | Gate 3 |
| `runtime_check_test.go` | Frozen 32-goroutine hammer & lease takeover verifier *(do not edit)* | Gate 5 |
| `seeded_bugs/m1..m4.go` | 4 subtle behavioral mutants *(do not edit)* | Gate 4 |

---

## Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`)

### 1. `IdempotencyStore`

```go
func NewIdempotencyStore() *IdempotencyStore
func (s *IdempotencyStore) Execute(
    ctx context.Context,
    tenantID, key, payloadHash string,
    fn func(context.Context) ([]byte, error),
) (ExecutionOutcome, error)
```

**Contract:**
- Reject blank/whitespace-only `tenantID`, `key`, or `payloadHash` with `ErrBlankKey`.
- Scope entries by `(tenantID, key)` so distinct tenants never collide or leak responses.
- **Completed entry hit:**
  - Matching `payloadHash` -> return a **defensive copy** of `Response` with `Replayed: true`.
  - Mismatched `payloadHash` -> return `ErrIdempotencyConflict`.
- **In-flight entry hit (single-flight coalescing):**
  - Mismatched `payloadHash` -> return `ErrIdempotencyConflict` immediately.
  - Matching `payloadHash` -> wait for the leader to finish while honoring `ctx.Done()`. If the leader succeeds, return a defensive copy with `Replayed: true`; if the leader fails, propagate the error.
- **Transient failure hygiene:**
  - If `fn` returns an error, delete the in-flight entry and wake waiters without caching the error in the completed ledger — subsequent retries MUST re-attempt `fn`.
- **Defensive immutability:**
  - Clone response bytes both on write and on every read (`bytes.Clone`) so neither `fn` nor any caller can mutate stored bytes.

### 2. `FencedOrderStore`

```go
func NewFencedOrderStore() *FencedOrderStore
func (s *FencedOrderStore) CreateOrder(orderID, initialStatus string) error
func (s *FencedOrderStore) AcquireLease(orderID, workerID string) (uint64, error)
func (s *FencedOrderStore) ApplyWrite(orderID string, fenceToken uint64, expectedVersion int64, newStatus string) (int64, error)
func (s *FencedOrderStore) GetOrder(orderID string) (OrderState, error)
```

**Contract:**
- `CreateOrder` creates a record with `Version = 1` and `CurrentFence = 0`.
- `AcquireLease` atomically increments and returns a strictly monotonic fencing token (`1, 2, 3, ...`), or `ErrOrderNotFound`.
- `ApplyWrite` validates:
  1. Order exists (`ErrOrderNotFound`),
  2. `fenceToken == 0 || fenceToken < order.CurrentFence` -> `ErrStaleFence`,
  3. `expectedVersion != order.Version` -> `ErrVersionConflict`,
  then increments `Version`, updates `Status`, and returns the new version.
- `GetOrder` returns an immutable `OrderState` value snapshot or `ErrOrderNotFound`.

### 3. Adversarial Test Suite (`learner_test.go`)

Write **at least 4** `Test*` functions (not starting with `TestAcceptance` or `TestRuntime`) that decisively catch:
- Replaying a previous response when `payloadHash` mismatches (`m1`),
- Permanently caching failed `fn` executions so retries stay poisoned (`m2`),
- Omitting `tenantID` from the cache key (`m3`),
- Skipping `fenceToken < order.CurrentFence` validation in `ApplyWrite` (`m4`).

---

## Drill B — Spec-First AI Audit (`drill_b_ai_audit.go`)

`PaymentCoordinator.Capture` was generated by an unchecked coding agent. Audit and eliminate all four defects:

1. **Unlocked check-then-act `map[string]CaptureResult`** bypassing `IdempotencyStore` (double-charges under concurrency + map race).
2. **Ignores `PayloadHash` and `TenantID`**, silently returning wrong receipts or colliding across tenants.
3. **Permanently caches charge errors** in a local `failed` map so transient PSP blips brick the payment key forever.
4. **Bypasses `req.FenceToken` and `req.ExpectedVersion`** by reading current state from `orders` and blindly overwriting it.

Repair `PaymentCoordinator.Capture` so it delegates through `IdempotencyStore.Execute`, validates fence & version **before** calling `chargeFn` (preventing zombie workers from charging cards), and commits atomically via `FencedOrderStore.ApplyWrite`.

---

## Verification Commands

```powershell
# Format & vet your module
gofmt -w modules\a04_idempotency_fencing
go vet ./modules/a04_idempotency_fencing

# Run all 5 automated evaluation gates
.\go.ps1 -Module a04
# or directly:
python scripts/eval_module.py a04
```

All 5 gates must pass:
1. Hygiene, `gofmt`, `go vet`, anti-cheat checks
2. Build & adversarial `learner_test.go` (≥ 4 passing tests)
3. Frozen acceptance tests (`TestAcceptanceA_*` and `TestAcceptanceB_*`)
4. **4/4** seeded mutants killed exclusively by your `learner_test.go`
5. Runtime invariants (32-goroutine contention hammer on both `IdempotencyStore` and `PaymentCoordinator`, defensive copy immutability, and lease takeover fence enforcement)
