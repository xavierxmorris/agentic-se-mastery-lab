# Module A05 Reference Solution · Transactional Outbox, Crash-Safe WAL Relay & Idempotent Inbox

> **Spoiler Warning:** Only review this guide after completing `modules/a05_outbox_inbox` and running the 5-stage gate (`.\go.ps1 -Module a05`).

---

## 1. Mental Model Recap: Why Dual-Writes Always Break Eventually

Whenever a service updates local durable state **and** notifies a remote broker in the same request path, there are four possible outcomes:

| Local Commit | Broker Publish | System State |
|---|---|---|
| Succeeds | Succeeds | Consistent (happy path) |
| Fails | Fails | Consistent |
| **Succeeds** | **Fails / Crashes** | **Lost event** — order exists, fulfillment never runs |
| **Fails** | **Succeeds** | **Phantom event** — downstream ships an order that does not exist |

The Transactional Outbox + Idempotent Inbox architecture eliminates both bad quadrants by:
1. Binding the domain write and the outbox event into **one atomic durable commit** (single JSONL WAL record + `f.Sync()`).
2. Decoupling delivery into a repeatable **at-least-once relay** that records `mark_published` strictly *after* broker acknowledgment.
3. Making the consumer **idempotent and version-monotonic** so redeliveries and out-of-order messages collapse cleanly to exact-once state transitions.

---

## 2. Drill A Walkthrough (`drill_a_core.go`)

### Step 1: Single-Frame JSONL WAL & Torn-Tail Recovery (`OpenTransactionalStore`)
- Every order commit writes **one newline-delimited JSON object** (`op: "commit_order"`) containing *both* `order` and `event` encoded via Go 1.27 `encoding/json/v2`.
- On startup, `OpenTransactionalStore` reads every line via `bufio.NewReader.ReadBytes('\n')` (avoiding `bufio.Scanner`'s 64 KiB token ceiling) and replays `commit_order` and `mark_published` entries into `orders`, `outbox`, and `nextSeq`.
- **Subtle production detail:** If a power cut leaves a partial JSON fragment on the final line, `OpenTransactionalStore` not only skips that torn final line, it also calls `os.Truncate(walPath, validOffset)`. Without truncation, the next appended WAL record would concatenate directly onto the partial tail without a leading newline and corrupt the newly committed record!
- Opening, writing, calling `f.Sync()`, and closing the WAL file per append under `s.mu` keeps every commit crash-durable while ensuring zero leaked file descriptors and seamless crash/reopen testing on both Windows and Linux.

### Step 2: Atomic Commit Ordering (`CreateOrderWithOutbox`)
The execution order is critical:
1. Validate all required fields (`OrderID`, `TenantID`, `EventID`, `AggregateID`, `EventType`, `AggregateVersion >= 1`).
2. Acquire `s.mu` and verify `order.OrderID` is not already present (`ErrDuplicateOrder`).
3. Invoke `beforeCommitHook()` **before** writing to disk or mutating any map — an injected crash leaves zero residue in memory or on disk.
4. Assign monotonic `Seq = s.nextSeq`, force `Published = false`, write the single JSONL line + `f.Sync()`.
5. Only after WAL durability succeeds, update `s.orders`, `s.outbox`, and increment `s.nextSeq`.

### Step 3: Lock-Split Crash-Safe Relay (`RelayPending`)
- `RelayPending` takes `s.relayMu` (serializing concurrent relays) **without** holding `s.mu` during network/broker `publish(ctx, ev)` calls, so `CreateOrderWithOutbox` and `GetOrder` never stall behind slow broker I/O.
- Pending events are snapshotted via `PendingOutbox()` (sorted ascending by `Seq` using `slices.SortFunc` + `cmp.Compare`).
- For each event: check `ctx.Err()`, call `publish(ctx, ev)`, and **only on `nil` error** acquire `s.mu`, append + fsync a `mark_published` WAL entry, and set `Published = true`.
- If `publish` fails on event `k`, the loop terminates immediately, returning `(publishedSoFar, err)` while leaving event `k` and later events unpublished in both memory and WAL.

### Step 4: Deduplicating & Monotonic Consumer (`IdempotentInbox.Process`)
- Validate non-blank `EventID`, `AggregateID`, `AggregateVersion >= 1`, and non-nil `handler`.
- Under `in.mu`:
  1. If `EventID` is in `in.processed`: return `(false, nil)` without invoking `handler`.
  2. If `event.AggregateVersion <= in.lastVersion[event.AggregateID]`: record `EventID` as seen, do **not** call `handler`, return `(false, nil)` (prevents state regression from delayed old versions).
  3. Call `handler(event)`. If it returns an error, leave both `processed` and `lastVersion` untouched so retries succeed later.
  4. Only on `handler == nil` error, record `in.processed[event.EventID]` and advance `in.lastVersion[event.AggregateID] = event.AggregateVersion`, returning `(true, nil)`.

---

## 3. Drill B Walkthrough (`drill_b_ai_audit.go`)

The starter `FulfillmentPipeline` exhibited three classic AI-generated anti-patterns:
1. **Phantom events on rejected orders:** `SubmitOrder` called `p.broker.Publish` before duplicate/validation checks. Hardening removes the direct broker call entirely and delegates to `p.store.CreateOrderWithOutbox(order, event, nil)`.
2. **Silent event loss on outage / restart:** `FlushOutbox` wiped `p.pending = nil` before calling `p.broker.Publish`, and stored everything purely in RAM. Hardening delegates to `p.store.RelayPending(ctx, p.broker.Publish)`, keeping events durably in the WAL until broker ack succeeds.
3. **Unprotected consumer (`HandleIncoming`):** Invoked `apply` directly. Hardening delegates to `p.inbox.Process(ev, apply)`, enforcing both `EventID` deduplication and monotonic `AggregateVersion`.

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go`–`m4.go`)

| Mutant | Injected Defect | Production Impact | Killing Test in `learner_test.go` |
|---|---|---|---|
| **`m1.go`** | Inserts `s.orders[order.OrderID] = order` **before** running `beforeCommitHook()` | Partial state on crash: order exists with no outbox event, and retry fails with `ErrDuplicateOrder` | `TestCreateOrderCrashLeavesNoPartialState` — checks `GetOrder` returns `false` after `ErrInjectedCrash` and subsequent retry succeeds |
| **`m2.go`** | Writes `mark_published` and sets `Published = true` **before** checking `publish` error | Silently drops outbox events permanently during broker outages | `TestRelayPendingRetainsEventOnBrokerFailure` — fails broker on 2nd event and asserts it stays in `PendingOutbox()` both in memory and after WAL reopen |
| **`m3.go`** | Skips `processed[EventID]` check and uses strict `<` instead of `<=` | Duplicate broker redeliveries execute `handler` twice (double-charge / double-shipment) | `TestInboxSuppressesDuplicateEventID` — delivers identical `EventID` twice and asserts `execCount == 1` |
| **`m4.go`** | Omits `AggregateVersion <= lastVersion` stale-event guard | Delayed out-of-order events (`v1` arriving after `v3`) overwrite newer state with older state | `TestInboxRejectsStaleOutOfOrderVersion` — delivers `v3` then distinct `EventID` `v1` and asserts state stays at `v3` and `execCount == 1` |

---

## 5. Socratic Grilling (Test Your Mental Model)

### Q1. Why can't we achieve "exactly-once delivery" between `TransactionalStore` and an external broker?
<details><summary>Reveal Answer</summary>

Even when `RelayPending` writes `mark_published` strictly *after* `broker.Publish` returns `nil`, the process can crash in the tiny window **after** the broker accepts the message and **before** `mark_published` is flushed to disk. On restart, the relay sees the event as still unpublished and sends it a second time. Therefore, the producer-to-broker link is fundamentally **at-least-once**, and **effective exactly-once processing** is achieved only by pairing at-least-once delivery with an **Idempotent Inbox** on the consumer side.

</details>

### Q2. Why did `OpenTransactionalStore` need `os.Truncate(walPath, validOffset)` after ignoring a torn final JSONL line?
<details><summary>Reveal Answer</summary>

If a crash cuts a write mid-line without a trailing `\n` (e.g. `{"op":"commit_order","order":{"order_id":"ord-half`), ignoring it in memory is not enough: the next `O_APPEND` write would immediately follow `"ord-half` on the *same* line (`{"op":"commit_order",...{"op":"commit_order",...}\n`), making the next valid commit unparseable JSON on the following restart! Truncating back to the byte offset of the last valid complete line restores a clean newline boundary before new appends occur.

</details>

### Q3. Why does `IdempotentInbox` need BOTH `EventID` deduplication AND `AggregateVersion` monotonicity?
<details><summary>Reveal Answer</summary>

- `EventID` deduplication alone does **not** prevent a distinct older event (`ev-1`, version 1) from arriving *after* a newer event (`ev-3`, version 3) across partitioned or retried queues and regressing state backward from `SHIPPED` to `CREATED`.
- `AggregateVersion` monotonicity alone handles ordering within one aggregate, while recording processed `EventID`s gives exact duplicate rejection even for same-version replays and cleanly captures suppressed stale `EventID`s without re-evaluating downstream business logic.

</details>

### Q4. Why must `IdempotentInbox.Process` NOT mark `EventID` processed when `handler(event)` returns an error?
<details><summary>Reveal Answer</summary>

If `handler` fails due to a transient downstream error (e.g. database deadlock or timeout) and the inbox still recorded `EventID` as processed, every subsequent redelivery from the broker would be silently dropped as a "duplicate", permanently losing the state transition. Marking processed **only** after `handler` returns `nil` preserves at-least-once retryability until the side effect succeeds.

</details>

### Q5. Why does `RelayPending` use a separate `relayMu` instead of holding `s.mu` across `publish(ctx, ev)`?
<details><summary>Reveal Answer</summary>

Holding `s.mu` while executing an external network call (`publish`) would block all concurrent `CreateOrderWithOutbox` and `GetOrder` requests for the entire duration of broker latency or timeouts—turning a slow broker into a complete write outage on your order database (defeating the decoupling purpose of the outbox!) and risking deadlock if a callback or hook inspects store state. Separating `relayMu` serializes relay workers while keeping local WAL writes fast and independent of broker health.

</details>
