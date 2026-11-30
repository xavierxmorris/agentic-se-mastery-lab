# Module A05 · Transactional Outbox, Crash-Safe WAL Relay & Idempotent Inbox

**Domain:** `OrderPulse` durable order-commit, WAL-backed outbox relay & deduplicating fulfillment inbox (`package a05outbox`)  
**Toolchain:** Go `1.27` stdlib only (`encoding/json/v2`, `os`, `bufio`, `sync`, `slices`)  
**Estimated Time:** 60–90 minutes (`10m` Mental Model · `35m` Drill A Cold-Turkey · `25m` Drill B AI-Diff Audit · `15m` Gate & Socratic Review)

---

## 1. Mental Model & Agentic-Era ROI

The **Dual-Write Problem** is the single most common distributed-systems bug produced by coding agents. Ask an LLM to *"save an order and publish an `order.created` event"*, and it will almost always write:

```go
db.SaveOrder(order)         // succeeds
broker.Publish(orderEvent)  // fails or process crashes right here -> LOST EVENT!
```
Or, trying to be clever, it reverses the order:
```go
broker.Publish(orderEvent)  // succeeds
db.SaveOrder(order)         // fails on duplicate/constraint -> PHANTOM EVENT!
```

No `try/catch` or retry loop around two independent resources (a local database/WAL and an external message broker) can make them atomic without distributed two-phase commit (which destroys availability). Instead, production distributed systems split durability and delivery into two composable invariants:

1. **Atomic Transactional Outbox (Producer Side):** Persist the domain record (`OrderRecord`) and its outbound event (`OutboxEvent`) in **one atomic durable write** (here, a single JSONL WAL commit frame + `f.Sync()`). A crash before commit leaves **neither**; a crash after commit guarantees **both** survive recovery.
2. **At-Least-Once Crash-Safe Relay:** A separate relay reads unpublished outbox events in sequence order and marks an event published **only after** `publish` returns `nil` (durably appending a `mark_published` WAL entry + `f.Sync()`). Because the process can still crash *between* `publish` succeeding and `mark_published` flushing, the relay guarantees **at-least-once** delivery — meaning duplicates *will* happen.
3. **Monotonic Idempotent Inbox (Consumer Side):** Consumers absorb duplicates and network reordering safely by tracking processed `EventID`s **and** the highest applied `AggregateVersion` per `AggregateID`. State is only updated (and the event marked processed) when the handler returns `nil`.

```text
  [CreateOrderWithOutbox]
           │
           ▼  1 atomic WAL frame (order + outbox event) + fsync
   ┌───────────────┐        RelayPending (Seq order)        ┌─────────────────┐
   │  JSONL  WAL   │ ─────────────────────────────────────► │ Message Broker  │
   │  (Durable)    │ ◄─── mark_published ONLY after nil ─── │ (At-Least-Once) │
   └───────────────┘                                        └────────┬────────┘
                                                                     │ duplicates &
                                                                     │ reordered versions
                                                                     ▼
                                                            ┌─────────────────┐
                                                            │ IdempotentInbox │
                                                            │ • EventID dedup │
                                                            │ • ver > lastVer │
                                                            └─────────────────┘
```

---

## 2. Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`, AI OFF)

Implement the core types and methods in `drill_a_core.go` using Go 1.27 stdlib only (`encoding/json/v2`, `os`, `bufio`, `sync`, `slices`):

### Exported Contract

- **Sentinel Errors:**
  - `ErrNotImplemented`
  - `ErrDuplicateOrder`
  - `ErrInvalidEvent`
  - `ErrInjectedCrash`
- **Data Types:**
  - `OrderRecord { OrderID, TenantID, Status string; Version int64 }`
  - `OutboxEvent { EventID string; Seq uint64; AggregateID string; AggregateVersion int64; EventType, Payload string; Published bool }`
- **`TransactionalStore`:**
  - `OpenTransactionalStore(walPath string) (*TransactionalStore, error)` — opens/creates the JSONL WAL at `walPath`, replays all committed orders, outbox entries, and `mark_published` records into memory (`orders`, `outbox`, `nextSeq`), and safely ignores/truncates any torn/incomplete final JSON line from a mid-write crash.
  - `CreateOrderWithOutbox(order OrderRecord, event OutboxEvent, beforeCommitHook func() error) error` — validates non-blank `OrderID`, `TenantID`, `EventID`, `AggregateID`, `EventType` and `event.AggregateVersion >= 1` (`ErrInvalidEvent`), rejects duplicate `OrderID` (`ErrDuplicateOrder`), invokes `beforeCommitHook()` (if non-nil) **before** persisting or mutating anything, and writes **one atomic single-line commit record** (`order` + `event`) + `f.Sync()` to the WAL before updating in-memory state.
  - `GetOrder(orderID string) (OrderRecord, bool)` — concurrency-safe lookup.
  - `PendingOutbox() []OutboxEvent` — returns unpublished events sorted by `Seq` ascending.
  - `RelayPending(ctx context.Context, publish func(context.Context, OutboxEvent) error) (int, error)` — publishes pending events in `Seq` ascending order; writes a durable `mark_published` WAL entry + sets `Published = true` **only after** `publish` returns `nil`. On failure at event `k`, returns the count published so far plus the error while leaving event `k` pending for retry.
- **`IdempotentInbox`:**
  - `NewIdempotentInbox() *IdempotentInbox`
  - `Process(event OutboxEvent, handler func(OutboxEvent) error) (applied bool, err error)` — validates non-blank `EventID`, `AggregateID`, `AggregateVersion >= 1`, and non-nil `handler` (`ErrInvalidEvent`); returns `(false, nil)` without calling `handler` if `EventID` was already processed; treats `event.AggregateVersion <= lastVersion[event.AggregateID]` as stale (records `EventID` seen, does **not** call `handler`, returns `(false, nil)`); invokes `handler(event)` and marks `EventID` processed + updates `lastVersion` **only if** `handler` returns `nil` (returning `(true, nil)`).

### Adversarial Tests (`learner_test.go`)

Write **at least 4 `Test*` functions** (not starting with `TestAcceptance` or `TestRuntime`) that pass on your implementation and kill **4/4 seeded mutants** in `seeded_bugs/m1.go`..`m4.go`:
1. Crash hook in `CreateOrderWithOutbox` leaves neither order nor outbox entry.
2. `RelayPending` leaves failed events pending (both in memory and after WAL reopen) when `publish` fails.
3. `IdempotentInbox.Process` suppresses duplicate `EventID` redeliveries without re-invoking `handler`.
4. `IdempotentInbox.Process` blocks stale out-of-order `AggregateVersion` events without regressing state.

---

## 3. Drill B — Adversarial AI-Diff Audit (`drill_b_ai_audit.go`, Review Mode)

Inspect `FulfillmentPipeline` in `drill_b_ai_audit.go`. It looks clean and compiles, yet commits three production-breaking dual-write and consumer mistakes:

1. **Direct Broker Dual-Write (`SubmitOrder`):** Calls `broker.Publish` *before* validating/persisting the order, emitting phantom broker events when duplicate or invalid orders are rejected.
2. **Premature Outbox Clearing & No Durability (`FlushOutbox`):** Clears pending events before checking whether `broker.Publish` succeeded, silently dropping events during outages and losing all state on process restart.
3. **Naive Consumer (`HandleIncoming`):** Calls `apply` directly without `EventID` deduplication or `AggregateVersion` monotonicity checks, double-applying duplicates and regressing state on out-of-order events.

Refactor `FulfillmentPipeline` to compose `TransactionalStore`, `RelayPending`, and `IdempotentInbox` while preserving the exact exported API (`Broker`, `FulfillmentPipeline`, `NewFulfillmentPipeline`, `SubmitOrder`, `FlushOutbox`, `HandleIncoming`, `OrderExists`).

---

## 4. Evaluate Your Work (5-Stage Automated Gate)

```powershell
# Run all 5 automated gates on Module A05
.\go.ps1 -Module a05

# Or cross-platform Python CLI:
python scripts/eval_module.py a05
```

All 5 gates must pass:
- **Gate 1:** `gofmt`, `go vet`, and anti-cheat checks.
- **Gate 2:** Clean build + `>= 4` passing adversarial tests in `learner_test.go`.
- **Gate 3:** Frozen `TestAcceptanceA_*` and `TestAcceptanceB_*` (with `-race` where available).
- **Gate 4:** `4/4` behavioral mutant kills (`m1`–`m4`) by `learner_test.go` alone.
- **Gate 5:** `TestRuntime_*` end-to-end crash-and-reload WAL recovery + duplicate/reordered inbox convergence.
