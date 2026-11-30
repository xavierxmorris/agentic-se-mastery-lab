# Solution Guide — Module A04: Idempotency Ledgers, Single-Flight Coalescing, CAS & Fencing Tokens

---

## 1. Mental Model: Two-State Idempotency + Storage-Enforced Fencing

### Layer 1: Three-Phase Single-Flight Idempotency Ledger
A naive `sync.Map` or `if cached { return }; fn(); cache[k] = res` fails catastrophically under concurrent retries because two goroutines both observe a cache miss before either finishes `fn`. A production idempotency store splits key state into two maps guarded by a short-held mutex:

```text
Lookup (tenantID, key) under mu.Lock():
  1. In completed?
       - payloadHash != stored.payloadHash  -> ErrIdempotencyConflict
       - payloadHash == stored.payloadHash  -> return bytes.Clone(stored.response), Replayed=true
  2. In inFlight?
       - payloadHash != flight.payloadHash  -> ErrIdempotencyConflict (fail fast!)
       - payloadHash == flight.payloadHash  -> unlock mu; select on <-ctx.Done() vs <-flight.done
  3. Neither (become leader):
       - insert &inFlightEntry{payloadHash, done: make(chan struct{})} into inFlight
       - unlock mu; execute fn(ctx) WITHOUT holding lock!
       - re-lock mu; delete from inFlight
       - if err == nil: persist bytes.Clone(resp) into completed + flight.response
       - if err != nil: store flight.err (DO NOT add to completed!)
       - close(flight.done); unlock mu
```

Because `close(flight.done)` happens-before any waiter receives from `<-flight.done`, reading `flight.response` and `flight.err` after `<-flight.done` is guaranteed race-free by the Go memory model.

### Layer 2: Monotonic Fencing Tokens + Optimistic CAS
Distributed leases expire — a paused worker ("zombie") can wake up milliseconds *after* another worker acquired a new lease. Even if the database row is still at `Version == 1`, a **storage-enforced fencing token** catches the stale worker:
- Every `AcquireLease` atomically increments `CurrentFence` (`1 -> 2 -> 3`).
- `ApplyWrite` enforces `fenceToken >= CurrentFence && fenceToken != 0` **before** checking `expectedVersion == Version`.

---

## 2. Drill A Step-by-Step Rationale (`drill_a_core.go`)

### `IdempotencyStore`
- **Composite struct key (`ledgerKey{tenantID, key}`):** Using a Go struct map key avoids string concatenation bugs (`"a:b"+"c"` vs `"a"+"b:c"`), eliminates heap allocations on lookup, and enforces tenant isolation by construction.
- **Never hold `s.mu` across `fn(ctx)`:** Holding the mutex while executing an external payment RPC would serialize all unrelated tenants and deadlock if `fn` re-enters. The `inFlight` map lets unrelated keys proceed in full parallel while coalescing duplicate requests for the same `(tenantID, key)`.
- **Panic cleanup safety:** A `finished` guard inside `defer` guarantees that if `fn` panics, the in-flight entry is evicted and `flight.done` is closed so coalesced waiters never hang forever.
- **Defensive copying (`bytes.Clone`):** Cloning both on store (`stored := bytes.Clone(resp)`) and on every return (`bytes.Clone(stored)`) ensures neither the producer's buffer nor any caller mutating `out.Response[i]` can corrupt the ledger.

### `FencedOrderStore`
- **`sync.RWMutex` protection:** Serializes `CreateOrder`, `AcquireLease`, and `ApplyWrite`, while allowing concurrent read snapshots via `GetOrder`.
- **Value return from `GetOrder`:** Returning `OrderState` by value prevents callers from holding pointers into internal store state.
- **Check order in `ApplyWrite`:** Reject `ErrOrderNotFound`, then `ErrStaleFence` (`fenceToken == 0 || fenceToken < CurrentFence`), then `ErrVersionConflict` (`expectedVersion != Version`). Only when both checks pass does `Version` increment and `Status` change.

---

## 3. Drill B Step-by-Step Audit & Fix (`drill_b_ai_audit.go`)

The AI-generated `PaymentCoordinator` starter had four severe production defects:

| # | Defect in Starter | Real-World Failure Mode | Fix in Reference Solution |
| --- | --- | --- | --- |
| 1 | Local unlocked `p.cache` bypassing `IdempotencyStore` | Race condition + double-charging customer cards when concurrent retries hit simultaneously | Remove local maps completely; delegate through `p.idem.Execute(ctx, req.TenantID, req.IdempotencyKey, req.PayloadHash, ...)` |
| 2 | Keyed solely by `req.IdempotencyKey`, ignoring `TenantID` and `PayloadHash` | Cross-tenant receipt leakage and silent wrong-amount replays | Tenant scoping and payload-hash validation handled uniformly by `IdempotencyStore.Execute` |
| 3 | Stored errors in `p.failed[req.IdempotencyKey]` forever | Single 504 payment-gateway blip permanently bricks that checkout key | Rely on `IdempotencyStore.Execute`, which evicts failed in-flight entries so retries succeed |
| 4 | Fetched latest `state.CurrentFence` & `state.Version` to overwrite order | Completely bypassed fencing & CAS — zombie workers charged cards and clobbered newer states | Inside the `Execute` callback: pre-check `req.FenceToken` and `req.ExpectedVersion` via `GetOrder` *before* calling `chargeFn`, then commit via `p.orders.ApplyWrite(req.OrderID, req.FenceToken, req.ExpectedVersion, "CAPTURED")` |

### Why Pre-Check Fence/Version INSIDE `idem.Execute` (Not Before It)?
- **If checked *before* `idem.Execute`:** A legitimate retry of an already-succeeded capture carries the original `ExpectedVersion: 1`, even though the order is now at `Version: 2`. Checking version first would falsely reject an idempotent replay with `ErrVersionConflict` instead of returning `{Replayed: true}`!
- **By checking *inside* the `Execute` callback:**
  1. Completed replays immediately hit the ledger and return the original receipt with `Replayed: true` (zero charges, zero writes).
  2. Fresh attempts from a stale worker fail fast with `ErrStaleFence` / `ErrVersionConflict` **before** `chargeFn` runs (preventing zombie charges).
  3. Final `ApplyWrite` re-verifies the exact same `FenceToken` and `ExpectedVersion` atomically under the store lock, closing any TOCTOU window during `chargeFn`.

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go` – `m4.go`)

| Mutant | Injected Defect | Why Naive Tests Miss It | Adversarial Test That Kills It |
| --- | --- | --- | --- |
| **`m1.go`** | Skips `payloadHash` comparison on replay and in-flight coalescing | Happy-path replay tests always reuse the same payload hash | `TestIdempotencyRejectsPayloadHashMismatch`: replays `(tenant-a, pay-100)` with `"sha256:bbb"` after `"sha256:aaa"` and asserts `ErrIdempotencyConflict` |
| **`m2.go`** | Persists failed `fn` errors into `s.completed` permanently | Tests that only check first-attempt error return never issue a second retry | `TestIdempotencyRetriesAfterTransientFailure`: injects a transient error on attempt 1, retries with the same key on attempt 2, and asserts recovery with `Replayed == false` |
| **`m3.go`** | Indexes maps only by `key`, omitting `tenantID` | Single-tenant unit tests never exercise two tenants sharing a key | `TestIdempotencyIsolatesTenantsWithSameKey`: runs `"tenant-alpha"` and `"tenant-beta"` with identical `"shared-key"` and asserts two independent executions |
| **`m4.go`** | `ApplyWrite` checks `fenceToken == 0` but omits `fenceToken < CurrentFence` | Single-worker tests always use the latest fence token | `TestFencedOrderStoreRejectsStaleFenceToken`: acquires `fence1`, then `fence2`, attempts `ApplyWrite` with `fence1` while `Version` is still `1`, and asserts `ErrStaleFence` |

---

## 5. Socratic Grilling Q&A

### Q1: Why is `ExpectedVersion` (optimistic CAS) alone NOT enough to stop zombie workers without a monotonic fencing token?

<details>
<summary>Reveal Answer</summary>

Consider Worker A acquiring a lease for `ord-1` (`Version = 1`) and pausing during a GC stop-the-world event. Worker B detects the expired lease, acquires a new lease (`CurrentFence = 2`), and is preparing to process `ord-1` (which is **still** at `Version = 1`!). If Worker A wakes up right then and only `ExpectedVersion == 1` is checked, Worker A's stale write succeeds — corrupting the order or triggering a duplicate external side effect right under Worker B's feet. A storage-checked monotonic fencing token rejects Worker A immediately (`1 < 2 -> ErrStaleFence`) even before Worker B writes.

</details>

### Q2: Why must an idempotency store NEVER permanently cache `fn` errors, yet STILL coalesce concurrent callers during a failing leader?

<details>
<summary>Reveal Answer</summary>

Most errors in distributed payment paths are transient (network timeouts, 503 rate limits, expired leases). Caching an error permanently turns a 200ms downstream blip into a permanent outage for that checkout key. However, while the leader is actively executing, coalescing concurrent duplicate retries avoids fanning out N simultaneous charges to the payment processor. When the leader returns an error, removing the key from `inFlight` and waking waiters propagates that attempt's failure cleanly while leaving the ledger clean for the next backoff retry.

</details>

### Q3: What happens if a coalesced waiter's `context.Context` cancels while the leader's `fn` is still running? Should we cancel the leader?

<details>
<summary>Reveal Answer</summary>

No! Canceling the leader because one duplicate waiter timed out would abort the work for the leader and all other healthy waiters (a classic self-inflicted DoS under retry storms). The canceled waiter should simply return `ctx.Err()` via `select { case <-ctx.Done(): ... case <-flight.done: ... }` while the leader finishes normally and populates the completed ledger for future retries.

</details>

### Q4: Why is `bytes.Clone` required on BOTH write into the ledger AND read back out of the ledger?

<details>
<summary>Reveal Answer</summary>

Go slices are thin headers (`ptr, len, cap`) pointing to shared backing arrays. If you don't clone on **write**, `fn` might reuse or zero its pooled buffer after returning, silently corrupting the stored bytes. If you don't clone on **read**, caller 1 modifying `outcome.Response[0]` would mutate the cached backing array seen by caller 2 (and create a data race under concurrent replays!). Cloning at both boundaries guarantees true immutability.

</details>

### Q5: In `PaymentCoordinator.Capture`, what could still go wrong if a network crash happens *between* `chargeFn` succeeding and `orders.ApplyWrite` running?

<details>
<summary>Reveal Answer</summary>

If the process crashes right after the external PSP charges the card but before `ApplyWrite` commits `"CAPTURED"`, the local `IdempotencyStore` has not persisted the completed receipt yet. In production, you close this remaining cross-system gap by (1) forwarding the exact `(TenantID, IdempotencyKey)` to the external payment provider's own idempotency header so retries return the original PSP receipt without double-charging, and (2) using a durable database transaction / transactional outbox (covered in Module A05!).

</details>
