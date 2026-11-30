# Module A06 Reference Solution · Resilience, Backpressure, Circuit Breakers & Dead-Letter Queues

> **Spoiler Warning:** Only review this guide after completing `modules/a06_resilience_backpressure` and running the 5-stage gate (`.\go.ps1 -Module a06`).

---

## 1. Mental Model Recap: Controlling Amplification Under Failure

When a downstream webhook endpoint slows down or fails, an unguarded caller creates **three compounding failure loops**:
1. **Retry amplification** (every failing request fans out into `N` lockstep waves unless bounded by **Full Jitter** and a **Retry Budget**).
2. **Resource exhaustion** (goroutines sleeping on dead endpoints and unbounded slices growing until OOM unless guarded by a **Circuit Breaker**, `ctx.Done()` cancellation, and a **Bounded Queue**).
3. **Poison-pill loops** (unrecoverable jobs blocking the queue forever unless classified via `isRetryable` and isolated into a **Dead-Letter Queue**).

Go 1.27's `testing/synctest` makes every time-dependent resilience invariant (30-second cooldowns, exponential backoff cancellation, concurrent Half-Open probing) 100% deterministic and sub-millisecond to test.

---

## 2. Drill A Walkthrough (`drill_a_core.go`)

### Step 1: Overflow-Safe Full Jitter (`FullJitterDelay`)
- Even shifting `base << 30` overflows signed 64-bit `time.Duration` when `base >= 9 * time.Second` (`9e9 * 2^30 > math.MaxInt64`).
- Instead of bit-shifting directly, we iteratively double `capDelay` while checking `if capDelay >= maxDelay/2 { capDelay = maxDelay; break }`, guaranteeing zero signed overflow for any `attempt` (even `attempt = 100`) and any valid `time.Duration`.
- We sample uniformly in `[0, capDelay]` via `math/rand/v2`'s `rng.Int64N(int64(capDelay) + 1)` (with an explicit `math.MaxInt64` guard).

### Step 2: Context-Aware, Budgeted Retry Engine (`ExecuteWithRetry`)
1. Validate `fn != nil`, `MaxAttempts >= 1`, `BaseDelay > 0`, `MaxDelay >= BaseDelay`, `MaxRetriesInBudget >= 0`.
2. Before each attempt, check `ctx.Err()` so an already-canceled caller performs zero work.
3. On error from `fn(ctx)`:
   - Return immediately if `ctx.Err() != nil` or `isRetryable != nil && !isRetryable(err)` or `attempt == cfg.MaxAttempts`.
   - Before sleeping, enforce both per-call `cfg.MaxRetriesInBudget` and shared `cfg.Budget.TryConsume()`, returning `fmt.Errorf("%w: %w", ErrBudgetExhausted, err)` when exhausted.
   - Compute `FullJitterDelay` and wait on `time.NewTimer(delay)` inside a `select` with `<-ctx.Done()`. Calling `timer.Stop()` on cancellation prevents timer retention and exits instantaneously inside `testing/synctest`.

### Step 3: Single-Probe 3-State Circuit Breaker (`CircuitBreaker`)
- `cb.mu` protects only state transitions — **never** held while invoking `fn()` — so concurrent callers during an active Half-Open probe fail fast immediately with `ErrCircuitOpen` rather than piling up on a mutex.
- `State()` computes cooldown expiry dynamically (`cb.state == StateOpen && time.Since(cb.openedAt) >= cb.cooldown -> StateHalfOpen`).
- `Execute(fn)`:
  - When `StateOpen` and cooldown has elapsed, atomically sets `cb.state = StateHalfOpen` and `cb.probeInFlight = true` under `cb.mu`, admitting **exactly one** probe goroutine.
  - Any concurrent goroutine arriving while `cb.state == StateHalfOpen && cb.probeInFlight` returns `ErrCircuitOpen` immediately.
  - A `defer` guard protects against panics inside `fn()` so `probeInFlight` can never wedge the breaker permanently.
  - Probe success transitions `HalfOpen -> Closed` (`failures = 0`); probe failure transitions `HalfOpen -> Open` and refreshes `openedAt = time.Now()`.

### Step 4: Explicit Backpressure & DLQ (`BoundedQueue`)
- `Enqueue` checks `len(q.items) >= q.capacity` under `q.mu` and immediately returns `ErrQueueFull` (fail-fast backpressure instead of unbounded slice growth).
- `ProcessNext` validates `cfg` and `worker` *before* dequeuing so invalid configuration never drops a job, pops FIFO under `q.mu`, runs `worker` outside the lock via `ExecuteWithRetry` while counting actual attempts, and records a `DeadLetter{Job, Reason, Attempts}` on any non-`context.Canceled` failure.
- `DLQ()` returns `slices.Clone(q.dlq)` so external readers cannot mutate or race internal queue state.

---

## 3. Drill B Walkthrough (`drill_b_ai_audit.go`)

Hardening `WebhookSender` fixes all 4 AI-generated resilience bugs:
1. **`IsRetryableHTTP`:** Explicitly returns `false` for `nil`, `ErrCircuitOpen`, `ErrBudgetExhausted`, `ErrInvalidConfig`, and `context.Canceled`. Using `errors.As(err, &httpErr)`, returns `true` **only** for `429` and `500..599` (rejecting `400`, `401`, `403`, `404`, `422`, etc.). Non-HTTP transport errors default to retryable (`true`).
2. **Full Jitter + Context Cancellation:** Delegates retry orchestration to `ExecuteWithRetry(ctx, s.cfg, s.rng, IsRetryableHTTP, ...)` instead of `time.Sleep(BaseDelay * attempt)`.
3. **Circuit Breaker Gating & 4xx Isolation:** Wraps `deliver(c)` inside `s.breaker.Execute(...)`. If `deliver(c)` returns a non-retryable client error (`400`/`404`/`422`), `Send` captures it in `clientErr` and returns `nil` to `s.breaker.Execute` so a healthy downstream server is **not** penalized by malformed requests, while still returning `clientErr` to `ExecuteWithRetry` (which immediately halts without retrying).
4. **No Retrying `ErrCircuitOpen`:** Because `IsRetryableHTTP(ErrCircuitOpen)` is `false`, once the circuit opens, `ExecuteWithRetry` returns `ErrCircuitOpen` immediately without sleeping or retrying.

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go`–`m4.go`)

| Mutant | Injected Defect | Production Impact | Killing Test in `learner_test.go` |
|---|---|---|---|
| **`m1.go`** | `ExecuteWithRetry` ignores `isRetryable` predicate | Retries permanent 4xx / validation failures repeatedly, wasting latency and retry budget | `TestExecuteWithRetryStopsImmediatelyOnNonRetryableError` — asserts `attempts == 1` for non-retryable error |
| **`m2.go`** | `FullJitterDelay` returns constant `base` (no jitter, no exponential growth) | Synchronized retry waves create thundering herds on recovering backends | `TestFullJitterDelayGrowsExponentiallyWithVarianceAndCap` — asserts `>= 5` distinct delays on attempt 1 and delays `> base` on attempt 5 |
| **`m3.go`** | `CircuitBreaker` never transitions `Open -> HalfOpen` after cooldown | Single transient outage permanently bricks the service until manual restart | `TestCircuitBreakerRecoversAfterCooldown` — advances virtual clock past cooldown in `synctest` and asserts recovery to `StateClosed` |
| **`m4.go`** | `BoundedQueue.Enqueue` omits capacity check | Unbounded memory growth and OOM crash under downstream slowdown | `TestBoundedQueueEnforcesCapacityAndDeadLettersFailures` — asserts 3rd enqueue on capacity-2 queue returns `ErrQueueFull` |

---

## 5. Socratic Grilling (Test Your Mental Model)

### Q1. Why does Full Jitter (`rand[0, cap]`) outperform Equal Jitter or pure exponential backoff under fleet-wide outages?
<details><summary>Reveal Answer</summary>

Pure exponential backoff (`base * 2^(attempt-1)`) keeps all callers synchronized in discrete spikes: 10,000 clients that failed together still collide together at `t=1s`, `t=2s`, `t=4s`. Full Jitter spreads every retry uniformly across the entire `[0, cap]` interval, minimizing both peak contention and total work done by the backend while preserving low average recovery time (as demonstrated in Marc Brooker's classic AWS Architecture analysis of backoff and jitter).

</details>

### Q2. Why must HTTP `400 Bad Request` and `404 Not Found` NOT increment a Circuit Breaker's failure count?
<details><summary>Reveal Answer</summary>

A Circuit Breaker tracks **downstream dependency health**, not request payload validity. A `400` or `404` proves the downstream server accepted the TCP connection, parsed HTTP, and answered normally — the *caller's* request was bad. If `4xx` responses trip the breaker, one malformed tenant webhook (or an attacker sending bad payloads) can trip the breaker and deny service to every healthy customer sharing that destination.

</details>

### Q3. Why is single-probe exclusion essential during `StateHalfOpen`?
<details><summary>Reveal Answer</summary>

When a circuit breaker cools down under high traffic (e.g., 5,000 req/s), hundreds of concurrent goroutines hit `Execute` in the same millisecond. Without an atomic `probeInFlight` guard allowing **only one** probe through while rejecting the other 499 callers with `ErrCircuitOpen`, all 500 concurrent requests flood the fragile recovering service simultaneously — immediately re-crashing it before it can warm up.

</details>

### Q4. Why should a `context.Canceled` error inside `BoundedQueue.ProcessNext` NOT send the job to the Dead-Letter Queue?
<details><summary>Reveal Answer</summary>

`context.Canceled` signals a **local lifecycle event** (e.g., graceful server shutdown or caller timeout), not a poison-pill payload or permanent downstream rejection. Moving canceled jobs to the DLQ pollutes operator alerts with healthy work that simply wasn't given time to finish; in production, canceled jobs are typically left unacknowledged or re-enqueued for another worker.

</details>

### Q5. How does Go 1.27's `testing/synctest` advance a 30-second `CircuitBreaker` cooldown in under 5 milliseconds without mocking `time.Now`?
<details><summary>Reveal Answer</summary>

`synctest.Test` runs the test body inside an isolated concurrency **bubble** with its own synthetic clock starting at midnight UTC 2000-01-01. All calls to `time.Now()`, `time.Since()`, `time.Sleep()`, and `time.NewTimer()` inside the bubble consult the bubble clock. Whenever *every* goroutine in the bubble is durably blocked (such as sleeping on `time.Sleep(30*time.Second)` or waiting on a bubble-local channel/timer), the Go runtime immediately jumps the bubble clock forward to the next scheduled timer wake-up without burning real wall-clock time — eliminating both slow tests and clock-injection boilerplate.

</details>
