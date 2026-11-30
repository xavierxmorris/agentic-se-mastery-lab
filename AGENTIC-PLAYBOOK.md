# Agentic Software Engineering Playbook (Go 1.27 Edition)

This playbook translates the 10 modules of `agentic-se-mastery-lab` into repeatable day-to-day workflows for shipping production software with coding agents.

---

## 1. The 4-Step Closed-Loop Agentic Workflow

Never prompt an agent with *"build feature X"* and manually eyeball 800 lines of code. Always run a closed verification loop:

```text
1. SPEC      -> Define exact types, sentinel errors, state transitions & non-goals first.
2. HARNESS   -> Write executable invariants (acceptance tests, fuzz seeds, synctest clock,
                AST fitness checks, or mutant tests) BEFORE or alongside generation.
3. GENERATE  -> Delegate bounded implementation to the coding agent inside that contract.
4. AUDIT     -> Run the 5-stage gate + adversarial diff review targeting known AI failure modes.
```

---

## 2. Top 12 AI-Generated Code Failure Modes (and How to Catch Every One)

| # | Classic AI Failure Mode | Why It Looks Plausible | Deterministic Gate That Catches It | Practiced In |
|---|---|---|---|---|
| 1 | **Float money / silent unknown JSON fields / duplicate keys** | Compiles and passes simple happy-path JSON tests. | `encoding/json/v2` (`RejectUnknownMembers`, strict UTF-8 & duplicate-key rejection) + integer cents + AST check banning `float64`. | **A01** |
| 2 | **Vacuous mocked tests & silent error swallowing** | High line coverage with 100% passing assertions. | **Mutation testing** (seeded bugs must fail tests!), native `testing.F` fuzzing, and differential replay checks. | **A02** |
| 3 | **Leaked goroutines & unbuffered send deadlocks on cancel** | Succeeds whenever tasks finish without cancellation. | `testing/synctest` virtual-clock cancellation tests + Go 1.27 `runtime/pprof.Lookup("goroutineleak")` + `-race`. | **A03** |
| 4 | **Check-then-act idempotency race & payload-conflict bypass** | Works sequentially with 1 caller. | 32-goroutine hammer test (`atomic.Int32 == 1`) + same-key-different-payload conflict test + `-race`. | **A04** |
| 5 | **Zombie worker overwriting fresher state** | Single-worker tests never see lease expiry. | Monotonic fencing token test (`token < currentFence -> ErrStaleFence`) + CAS version check. | **A04** |
| 6 | **Dual-write bug (`db.Save(); broker.Publish()`)** | Works when DB and broker are both healthy. | Crash-before-commit hook + WAL file reload test + broker outage relay test + duplicate/out-of-order inbox test. | **A05** |
| 7 | **Retry storms & retrying non-retryable 4xx errors** | Passes transient 503 unit test. | `synctest` backoff-cap/jitter bounds check + 4xx immediate-abort test + retry budget + 3-state circuit breaker. | **A06** |
| 8 | **Breaking in-place schema changes & dropped extension fields** | Passes current-version unit tests. | Golden-vector matrix across `v1`/`v2`/`v3` + future unknown-field round-trip + dual-read fallback tests. | **A07** |
| 9 | **Domain core tangled with `time.Now()`, `os`, or `net/http`** | Works locally, impossible to test deterministically. | Pure-Go `go/ast` architectural fitness test running in CI on every PR. | **A08** |
| 10 | **Cross-tenant IDOR (`actor.Authenticated` without tenant match)** | Auth middleware passes valid JWT. | Default-deny authz matrix testing valid `admin` from Tenant B against Tenant A's resource. | **A09** |
| 11 | **Timing-unsafe HMAC `==`, missing replay window, `HasPrefix` path check** | Valid signatures and normal relative paths pass. | AST check for `hmac.Equal` + `os.OpenRoot`, replay test, sibling-prefix (`dir_evil`) & symlink escape tests. | **A09** |
| 12 | **Orphaned traces, leaked secrets in logs, $O(N^2)$ string concat** | Small dev payloads finish quickly and log cleanly. | W3C `traceparent` parser + `slog` JSON secret-leak scan + `testing.AllocsPerRun` budget + chaos transport test. | **A10** |

---

## 3. Making Any Go Repository "Agent-Ready"

Add these four structural guardrails to any Go codebase before letting autonomous agents open PRs:

1. **Tight `AGENTS.md` (<= 80 lines):** State exact verification commands (`gofmt`, `go vet`, `go test -race ./...`), forbidden patterns (no `unsafe`, no `time.Now()` in `internal/domain`, no swallowed errors), and boundary rules.
2. **Executable `go/ast` Fitness Test (`arch_fitness_test.go`):** Put your layer rules in a `go test` file (see **A08**). Agents read failing test output with exact `file:line + remediation` and self-correct immediately — prose rules get ignored after 20 turns.
3. **Deterministic Virtual-Clock & Chaos Tests (`testing/synctest`):** Never rely on `time.Sleep(500 * time.Millisecond)` tests. Flaky tests cause coding agents to thrash, retry blindly, or weaken assertions.
4. **Strict Serialization at Every Trust Boundary:** Standardize on Go 1.27 `encoding/json/v2` with `json.RejectUnknownMembers(true)` and `os.OpenRoot` for filesystem boundaries.

---

## 4. Reusable Agent Prompt Templates

### Template A — Spec-First Feature Implementation
```text
Implement the contract in `<file>.go` without changing exported signatures or weakening tests.
Invariants that MUST hold:
1. <invariant 1 — e.g. zero float64 arithmetic; fail closed on unknown JSON members>
2. <invariant 2 — e.g. zero leaked goroutines on ctx.Done(), verified via synctest + goroutineleak>
3. <invariant 3 — e.g. idempotent retry returns identical bytes; different payload returns ErrIdempotencyConflict>

After editing, run:
  gofmt -w <pkg> && go vet ./<pkg> && go test -race -count=1 ./<pkg>
Report exact test results and any remaining edge cases.
```

### Template B — Adversarial AI-Diff Audit (Use Before Merging Any Agent PR)
```text
Audit this diff adversarially as a principal distributed-systems & security engineer.
Do NOT summarize what the diff says it does — hunt for concrete failure modes:
1. Concurrency & cancellation: goroutine leaks, missing ctx.Done() selects, shared mutable maps/slices.
2. Data & retries: dual-writes, missing idempotency payload-hash check, stale fencing writes, non-retryable 4xx retries.
3. Evolution & contracts: float money, ignored unknown fields, breaking renames without dual-read.
4. Security & telemetry: missing tenant ownership check (IDOR), non-constant-time secret comparisons, path prefix checks instead of os.OpenRoot, secret leakage in slog attributes, broken traceparent propagation.
5. Vacuous tests: assertions that would still pass if core logic were mutated.

For every finding, cite file:line, failure scenario, and minimal concrete test that reproduces it.
```
