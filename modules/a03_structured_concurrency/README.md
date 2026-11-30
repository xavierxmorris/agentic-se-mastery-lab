# Module A03 — Structured Concurrency, `testing/synctest` & Go 1.27 `goroutineleak`

**Package:** `a03concurrency`  
**Domain:** OrderPulse concurrent order fulfillment dispatcher & hedged provider caller  
**Go 1.27 Stdlib Focus:** `sync.WaitGroup.Go`, `context.WithCancel`, `testing/synctest`, `runtime/pprof.Lookup("goroutineleak")`

---

## Why This Matters in Production

Unstructured concurrency ("fire-and-forget `go func()`") is the single largest source of latent memory leaks, cascading downstream overload, and flaky tests in Go microservices. Every goroutine you spawn MUST have:

1. **A strict ownership lifetime** — no function may return while child goroutines it spawned are still running.
2. **Bounded parallelism** — fan-out must never scale unboundedly with request batch size (`len(tasks)`).
3. **Propagated cancellation** — when a sibling fails or a hedged request wins, every remaining goroutine must receive cancellation via a derived `context.Context`.
4. **Non-blocking exit paths** — no child goroutine may block forever attempting to send on an unbuffered channel nobody is reading.

Go 1.27 gives you two first-class stdlib weapons to prove these properties deterministically:
- **`testing/synctest` (`synctest.Test`)**: executes concurrent code in an isolated bubble with a virtual clock so multi-second timeout/cancellation scenarios execute in milliseconds with zero flakes.
- **`runtime/pprof.Lookup("goroutineleak")`**: uses GC reachability analysis to pinpoint goroutines permanently parked on unreachable synchronization primitives.

---

## Module Architecture & Files

| File | Role | Mode |
| --- | --- | --- |
| `drill_a_core.go` | Implement `DispatchBatch` and `RaceFirstSuccess` | **Drill A (Cold-Turkey / AI OFF)** |
| `learner_test.go` | Write ≥ 4 adversarial tests that kill mutants `m1`–`m4` | **Drill A (Cold-Turkey / AI OFF)** |
| `drill_b_ai_audit.go` | Audit & repair flawed AI-generated `EnrichOrders` | **Drill B (AI Audit / AI ON)** |
| `acceptance_a_test.go` | Frozen oracle for Drill A *(do not edit)* | Gate 3 |
| `acceptance_b_test.go` | Frozen oracle for Drill B *(do not edit)* | Gate 3 |
| `runtime_check_test.go` | Frozen `synctest` + `goroutineleak` verifier *(do not edit)* | Gate 5 |
| `seeded_bugs/m1..m4.go` | 4 subtle behavioral mutants *(do not edit)* | Gate 4 |

---

## Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`)

### 1. `DispatchBatch`

```go
func DispatchBatch(
    ctx context.Context,
    maxConcurrency int,
    tasks []Task,
    fn func(context.Context, Task) (string, error),
) ([]Result, error)
```

**Contract:**
- Validate `maxConcurrency >= 1`; otherwise return `nil, ErrInvalidConcurrency`.
- If `len(tasks) == 0`, return `[]Result{}, nil` without calling `fn`.
- Execute `fn` with bounded concurrency `<= maxConcurrency` using `sync.WaitGroup.Go`.
- Preserve **exact input order** in the returned slice: `results[i].TaskID == tasks[i].ID`.
- Derive `childCtx, cancel := context.WithCancel(ctx)` with `defer cancel()`.
- On the **first error** returned by any task:
  - Record the first error (without racing),
  - Cancel `childCtx` immediately so in-flight siblings abort,
  - Stop launching remaining queued tasks,
  - Wait (`wg.Wait()`) until **every** launched goroutine exits cleanly before returning that error.
- If `ctx` is already canceled or cancels mid-dispatch, stop launching new tasks, wait for all in-flight workers, and return `ctx.Err()`.

### 2. `RaceFirstSuccess`

```go
func RaceFirstSuccess(
    ctx context.Context,
    calls []func(context.Context) (string, error),
) (string, error)
```

**Contract:**
- Validate `len(calls) > 0`; otherwise return `"", ErrNoProviders`.
- Launch all calls concurrently under a derived `childCtx, cancel := context.WithCancel(ctx)` with `defer cancel()`.
- Individual provider failures do **not** cancel other providers — wait for a winner unless every provider fails.
- As soon as the **first non-error result** arrives, cancel `childCtx`, wait (`wg.Wait()`) for all losing goroutines to finish cleanly, and return the winning result.
- Ensure losers **cannot block/leak** on channel sends (use a buffered channel sized `len(calls)` and/or `select` with `<-childCtx.Done()`).
- If all providers fail, return their joined error (`errors.Join`) or last error.
- If `ctx` cancels before any provider succeeds, cancel `childCtx`, wait for all goroutines, and return `ctx.Err()`.

### 3. Adversarial Test Suite (`learner_test.go`)

Write **at least 4** `Test*` functions (not starting with `TestAcceptance` or `TestRuntime`) that decisively catch:
- Ignoring `maxConcurrency` (unbounded spawning),
- Returning results in completion order instead of input order,
- Failing to cancel sibling goroutines when a task fails,
- Leaking loser goroutines in `RaceFirstSuccess` (verify using `testing/synctest` and/or `pprof.Lookup("goroutineleak")`).

---

## Drill B — Spec-First AI Audit (`drill_b_ai_audit.go`)

`EnrichOrders` was produced by an unreviewed coding agent. It compiles cleanly and looks plausible at a glance — **do not trust it**. Audit it line by line for:

1. **Unbounded goroutine fan-out** ignoring the `workers` cap.
2. **Concurrent unlocked `map[string]string` writes** (data race / fatal runtime crash).
3. **Unbuffered channel sends without `select` on `ctx.Done()`**, leaking goroutines after an early error return.
4. **Missing sibling cancellation and missing `wg.Wait()`** before returning.

Repair `EnrichOrders` so it satisfies the full concurrency, race-freedom, and zero-leak contract.

---

## Verification Commands

```powershell
# Format & vet your module
gofmt -w modules\a03_structured_concurrency
go vet ./modules/a03_structured_concurrency

# Run all 5 automated evaluation gates
.\go.ps1 -Module a03
# or directly:
python scripts/eval_module.py a03
```

All 5 gates must pass:
1. Hygiene, `gofmt`, `go vet`, anti-cheat checks
2. Build & adversarial `learner_test.go` (≥ 4 passing tests)
3. Frozen acceptance tests (`TestAcceptanceA_*` and `TestAcceptanceB_*`)
4. **4/4** seeded mutants killed exclusively by your `learner_test.go`
5. Runtime invariants (`testing/synctest` virtual time + Go 1.27 `goroutineleak` zero-leak proof)
