# Solution Guide — Module A03: Structured Concurrency, `testing/synctest` & `goroutineleak`

---

## 1. Mental Model: Structured Concurrency in Go 1.27

Think of every concurrent function call as a **lexical scope (a tree node)** with three strict invariants:

1. **Bounded Fan-Out (Backpressure):** Never let input cardinality dictate concurrency. Acquire a token from a buffered semaphore channel (`sem := make(chan struct{}, limit)`) **before** launching each worker, and release it with `defer func() { <-sem }()` inside the worker.
2. **Top-Down Cancellation Propagation:** Always derive `childCtx, cancel := context.WithCancel(ctx)` with `defer cancel()`. Sibling errors (in all-must-succeed fan-out) or a first winner (in hedged racing) trigger `cancel()` immediately so wasted downstream work aborts.
3. **Strict Join Before Return (`wg.Wait()`):** Every goroutine started with `wg.Go(...)` MUST terminate before the enclosing function returns. Combined with buffered result channels (or `select` with `<-childCtx.Done()`), this makes goroutine leaks structurally impossible.

### Subtle Go Pitfall: Pseudo-Random `select` Readiness

When acquiring a semaphore slot in a loop:

```go
if childCtx.Err() != nil {
    break
}
select {
case <-childCtx.Done():
    // stop
case sem <- struct{}{}:
    if childCtx.Err() != nil {
        <-sem
        break
    }
    ...
}
```

If both `childCtx.Done()` and `sem` are ready at the same instant, Go's `select` chooses **pseudo-randomly**. Checking `childCtx.Err() != nil` both *before* the `select` and *immediately after* acquiring `sem` guarantees zero extra tasks launch after cancellation.

---

## 2. Drill A Step-by-Step Rationale (`drill_a_core.go`)

### `DispatchBatch`
- **Input validation first:** Check `maxConcurrency < 1` (`ErrInvalidConcurrency`), then `len(tasks) == 0` (`[]Result{}, nil`), then pre-canceled `ctx.Err()`.
- **Lock-free order preservation:** Pre-allocate `results := make([]Result, len(tasks))`. Each goroutine receives its unique `idx` and writes exclusively to `results[idx]`. Because each index is disjoint and `wg.Wait()` establishes a happens-before edge before `results` is returned, zero mutexes are needed and `-race` is completely satisfied.
- **First-error recording:** Wrap `firstErr = err; cancel()` inside `sync.Once.Do` (`errOnce`). The first error wins deterministically, immediately cancels `childCtx`, and is read safely only after `wg.Wait()`.
- **`sync.WaitGroup.Go` (Go 1.25+):** Eliminates the classic `wg.Add(1)` / `defer wg.Done()` placement bugs while registering cleanly with `testing/synctest` bubbles.

### `RaceFirstSuccess`
- **Hedged call semantics:** Unlike `DispatchBatch`, an individual provider error does **not** cancel `childCtx`; the race continues until either one provider returns `err == nil`, all providers fail, or `ctx` cancels.
- **Leak-proof outcome delivery:** `outcomes := make(chan callOutcome, len(calls))` guarantees every spawned goroutine can deliver its result without ever blocking, even after the caller stops reading. Pairing the send with `select { case outcomes <- ...: case <-childCtx.Done(): }` adds a second line of defense.
- **Join on every exit path:** Whether returning a winner, returning `ctx.Err()`, or returning `errors.Join(errs...)` after all providers fail, `cancel()` + `wg.Wait()` executes before returning.

---

## 3. Drill B Step-by-Step Audit & Fix (`drill_b_ai_audit.go`)

The flawed AI starter in `EnrichOrders` had four interlocking bugs:

| # | Defect in Starter | Failure Mode in Production | Fix in Reference Solution |
| --- | --- | --- | --- |
| 1 | `for _, item := range items { go func(...) }` ignored `workers` | 10,000-item batch spawns 10,000 concurrent RPCs, exhausting sockets and tripping downstream rate limits | Semaphore `sem := make(chan struct{}, workers)` acquired before `wg.Go` |
| 2 | `results[it.OrderID] = val` without synchronization | Data race under `-race` and unrecoverable `fatal error: concurrent map writes` crash in production | Pre-allocate `values := make([]string, len(items))` and build `results` map sequentially after `wg.Wait()` |
| 3 | Unbuffered `errCh` and `doneCh` without `select` on `ctx.Done()` | On first error, the coordinator returns; remaining goroutines block forever trying to send -> permanent goroutine leak | Eliminate result channels completely; store error via `sync.Once` + write to `values[idx]` |
| 4 | Passed parent `ctx` directly and returned without `wg.Wait()` | Slow siblings keep hammering downstream APIs after caller already gave up | Derive `childCtx, cancel := context.WithCancel(ctx)`, call `cancel()` on first error, and always `wg.Wait()` before returning |

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go` – `m4.go`)

| Mutant | Injected Defect | Why Naive Tests Miss It | Adversarial Test That Kills It |
| --- | --- | --- | --- |
| **`m1.go`** | Removes semaphore in `DispatchBatch` (`maxConcurrency` ignored) | Functional tests checking only outputs pass because all results are still correct | `TestDispatchBatchEnforcesConcurrencyBound`: tracks atomic `active`/`peak` with `limit=2`, 10 tasks, and sleeps inside `synctest.Test`; fails immediately when `peak > 2` |
| **`m2.go`** | Appends results under a mutex in completion order instead of indexing `results[idx]` | Tests with uniform fast tasks or sorted-comparison assertions mask ordering bugs | `TestDispatchBatchPreservesInputOrder`: assigns reverse-staggered virtual delays (`40ms, 30ms, 20ms, 5ms`) in `synctest.Test` and asserts exact index equality `got[i].TaskID == tasks[i].ID` |
| **`m3.go`** | Passes parent `ctx` to tasks and never cancels siblings on first error | Error tests with instant sibling callbacks finish anyway and still return `firstErr` | `TestDispatchBatchCancelsSiblingsOnFirstError`: siblings block on `<-ctx.Done()` vs `time.After(5s)` in `synctest.Test`; without cancellation virtual time jumps to 5s and `siblingCanceled == 0` |
| **`m4.go`** | Unbuffered `outcomes` channel without `select` on `childCtx.Done()` and no `wg.Wait()` in `RaceFirstSuccess` | Tests that only assert the winning string return value pass while silently leaking N-1 goroutines per call | `TestRaceFirstSuccessCancelsAndReapsLosersWithoutLeak`: synchronizes losers via `ready`, verifies `inFlight == 0` and `loserExited == 3` immediately upon return, and inspects `pprof.Lookup("goroutineleak")` after `runtime.GC()` |

---

## 5. Socratic Grilling Q&A

### Q1: Why is writing to `results[idx]` from N goroutines race-free without a mutex, whereas writing to `resultsMap[id]` is a fatal bug?

<details>
<summary>Reveal Answer</summary>

A Go slice of length `N` allocates `N` distinct, fixed-address element slots in contiguous memory (`&results[0]`, `&results[1]`, ..., `&results[N-1]`). When goroutine `i` writes solely to `results[i]`, no two goroutines touch the same memory word, and the slice header itself is never mutated. Calling `wg.Wait()` establishes a happens-before relationship between every worker's write and the caller's subsequent read. By contrast, a Go `map` shares internal bucket arrays, hash metadata, and resize pointers across all keys; concurrent writes mutate shared structural metadata simultaneously, triggering the runtime's concurrent-write detector and aborting the process.

</details>

### Q2: Why does `synctest.Test` finish a 30-second timeout test in <1ms without relying on wall-clock sleeps?

<details>
<summary>Reveal Answer</summary>

`synctest.Test` runs all goroutines created inside the closure within an isolated scheduling bubble with a fake clock starting at `2000-01-01T00:00:00Z`. The fake clock advances **only** when every goroutine in the bubble is *durably blocked* (on bubble-local channels, `time.Sleep`/`time.After`, `sync.WaitGroup.Wait`, or `sync.Cond.Wait`). The instant all goroutines are durably blocked, the runtime jumps the fake clock directly to the earliest pending timer without burning real wall-clock time. Conversely, if the main bubble goroutine exits while another goroutine remains durably blocked (a leak), `synctest` detects the deadlock immediately and fails the test.

</details>

### Q3: How does Go 1.27's `pprof.Lookup("goroutineleak")` detect leaked goroutines without false positives on healthy background workers?

<details>
<summary>Reveal Answer</summary>

During garbage collection (`runtime.GC()`), the runtime traces reachability starting from runnable goroutines, globals, and live stack frames. A goroutine blocked on a channel or synchronization primitive is marked **leaked** only if the synchronization object(s) it is waiting on are unreachable from any runnable goroutine or timer/I/O source — meaning it is mathematically impossible for any code in the program to ever unblock it. Healthy background workers whose stop channel or network socket is still reachable from live code are *not* flagged.

</details>

### Q4: In `DispatchBatch`, why isn't `select { case <-childCtx.Done(): ... case sem <- struct{}{}: ... }` alone enough to stop launching tasks after cancellation?

<details>
<summary>Reveal Answer</summary>

Go's `select` specification explicitly chooses uniformly at random among all simultaneously ready cases. If `childCtx` is already canceled *and* `sem` still has buffer capacity (which is true whenever fewer than `maxConcurrency` tasks are currently running), `select` will pick `sem <- struct{}{}` roughly 50% of the time and needlessly launch another worker. Checking `if childCtx.Err() != nil` before the `select` (fast path) and again right after acquiring `sem` (releasing `<-sem` if canceled) makes the cancellation check deterministic.

</details>

### Q5: In `RaceFirstSuccess`, why should we STILL call `wg.Wait()` after canceling `childCtx`, even if `outcomes` is buffered so losers won't leak?

<details>
<summary>Reveal Answer</summary>

Buffering `outcomes` prevents permanent blocking on channel send, but returning without `wg.Wait()` breaks **structured concurrency**: losing provider callbacks may still be executing, mutating caller-owned telemetry/mocks, holding database connections, or logging after a test or HTTP handler has already completed. Calling `cancel()` followed by `wg.Wait()` guarantees that when `RaceFirstSuccess` returns, zero side effects from losing calls remain in flight — assuming callers' `fn(ctx)` implementations honor `ctx.Done()`.

</details>
