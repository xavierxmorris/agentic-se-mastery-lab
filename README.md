# Agentic SE & Distributed Systems Mastery Lab (Go 1.27)

A complete **10-module hands-on Go 1.27 workshop** (`A01`–`A10`, 60–90 minutes per block) teaching the **highest-value Software Engineering skills in the agentic coding era** — completely outside the Microsoft ecosystem and with **zero third-party runtime dependencies** (100% Go 1.27 standard library).

When coding agents drop the marginal cost of writing boilerplate toward zero, the bottleneck shifts decisively to **specification, verification harnesses, distributed failure modes, architectural boundaries, security invariants, and adversarial diff auditing**. Every module trains those exact leverage skills on a unified distributed spine (**`OrderPulse`** — an event-driven fulfillment & webhook platform):

1. **10m Mental Model & Agentic Era ROI** — what breaks in production when coding agents write happy-path code, and which invariants humans must design cold.
2. **35m Drill A: Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`, AI OFF)** — implement core contracts, concurrency, outbox/inbox, resilience, AST fitness, and security invariants from scratch, then write adversarial tests (including `testing.F` fuzzing and `testing/synctest`) that kill **100% of 4 seeded mutants (`m1`–`m4`)**.
3. **25m Drill B: Adversarial AI-Diff Audit (`drill_b_ai_audit.go`, AI ON / Review Mode)** — diagnose and harden a plausible, compiling AI-generated Go implementation hiding 3–4 realistic production bugs (float money rounding, goroutine leaks, check-then-act races, dual-write event loss, missing jitter/circuit breakers, IDOR bypasses, timing leaks, and $O(N^2)$ hot-path allocations).
4. **15m 5-Stage Automated Evaluation Gate + Socratic Grilling (`solutions/<module>/SOLUTION.md`)** — run `.\go.ps1 -Module aXX` (or `python3 scripts/eval_module.py aXX`), then test your mental model against 5 Socratic Grilling Q&As.

---

## Why Go 1.27 for Non-Microsoft Agentic-Era Software Engineering?

- **100% Non-Microsoft, Cloud-Native Standard:** Created at Google and powering Kubernetes, Docker, Terraform, Prometheus, etcd, CockroachDB, Tailscale, Temporal, NATS, and OpenTelemetry Collector.
- **Smallest Audit Surface for AI Diffs:** Explicit `if err != nil`, explicit `context.Context` cancellation, no hidden exceptions or macro magic — you can audit every failure path and lock boundary in an agent's PR directly.
- **Unmatched Built-In Verification Stdlib (Go 1.27.4, Verified Nov 2026):**
  - `testing/synctest` — deterministic virtual-clock concurrency testing in milliseconds.
  - `runtime/pprof` `goroutineleak` (GA in Go 1.27) — GC-backed leaked-goroutine detection.
  - `encoding/json/v2` (GA in Go 1.27) — strict UTF-8, duplicate-key rejection, `RejectUnknownMembers`, and `Deterministic` canonical encoding.
  - `os.OpenRoot` — traversal-proof and symlink-escape-proof filesystem confinement.
  - `go/ast` + `go/parser` — build automated architectural fitness tests in pure Go.
  - Native `go test -race`, `go test -fuzz`, `go test -bench -benchmem`, `log/slog`, and `math/rand/v2`.
- **Completes the 3-Language Modern SE Stack:** Pairs directly with [`python-se-fundamentals-lab`](https://github.com/xavierxmorris/python-se-fundamentals-lab) (AI/ML/evals) and [`rust-se-fundamentals-lab`](https://github.com/xavierxmorris/rust-se-fundamentals-lab) (systems/rewrites) by moving beyond single-node mechanics into **distributed cloud-native backend engineering**.

---

## Workshop Guides

- **[`WORKSHOP.md`](./WORKSHOP.md)** — Full 10-module curriculum, what matters most in the agentic coding era, Go vs TypeScript vs Rust vs Python analysis, 80/20 Human-vs-AI ROI matrix, and Mermaid dependency graph.
- **[`AGENTIC-PLAYBOOK.md`](./AGENTIC-PLAYBOOK.md)** — Practical playbook for Spec-First Agentic Development, Verification Harnesses, Auditing AI Diffs (Top 12 failure modes), and Agent-Ready Repository design.
- **[`docs/WORKSHOP.html`](./docs/WORKSHOP.html)** — Self-contained interactive HTML workshop handbook & progress tracker (`.\go.ps1 -OpenGuide`).
- **[`AGENTS.md`](./AGENTS.md)** — Repo-level coding-agent guardrails enforcing spoiler isolation and Go 1.27 production rules.

---

## Quickstart

Requires **Go `1.27+`** (tested on `go1.27.4`) and **Python `3.11+`** (for the isolated 5-stage evaluation runner). **Zero Docker daemons, databases, cloud keys, or third-party Go packages required.**

```powershell
# 1. Verify Go 1.27 toolchain, non-vacuous starters, and all 10 reference solutions (40/40 mutants)
.\go.ps1 -Check

# 2. List all 10 modules
.\go.ps1 -List

# 3. Evaluate your working code on any module (a01 .. a10)
.\go.ps1 -Module a01

# 4. Verify a module's spoiler-isolated reference solution (never touches your workspace)
.\go.ps1 -Module a01 -UseSolutions

# 5. Open the interactive HTML Workshop & Progress Tracker
.\go.ps1 -OpenGuide

# Cross-platform CLI equivalents (macOS / Linux / Windows / CI):
python3 scripts/eval_module.py a01
python3 scripts/eval_module.py all --use-solutions
python3 scripts/verify_all.py --race   # -race enforced automatically on Linux/macOS & CI
```

---

## Curriculum & Module Index (`OrderPulse` Distributed Spine)

All 10 packages share the **`OrderPulse`** distributed commerce & webhook domain while keeping decoupled contracts so you can progress sequentially (`A01 -> A10`) or target any high-leverage gap directly:

| Module | High-Value Agentic-Era Pillar & Go 1.27 Primitives | Module & Solution Guide |
|---|---|---|
| **A01** | Spec-First Contracts, `encoding/json/v2` Strict Parsing, Integer `Money` & SHA-256 Fingerprints | [`modules/a01_spec_contracts`](./modules/a01_spec_contracts/README.md) · [`SOLUTION.md`](./solutions/a01_spec_contracts/SOLUTION.md) |
| **A02** | Verification Harnesses, Native `testing.F` Fuzzing, Penny Conservation & Differential Oracles | [`modules/a02_verification_harness`](./modules/a02_verification_harness/README.md) · [`SOLUTION.md`](./solutions/a02_verification_harness/SOLUTION.md) |
| **A03** | Structured Concurrency, `context.Context`, `testing/synctest`, `WaitGroup.Go` & `goroutineleak` | [`modules/a03_structured_concurrency`](./modules/a03_structured_concurrency/README.md) · [`SOLUTION.md`](./solutions/a03_structured_concurrency/SOLUTION.md) |
| **A04** | Idempotency Ledgers, Single-Flight Coalescing, Optimistic CAS & Monotonic Fencing Tokens | [`modules/a04_idempotency_fencing`](./modules/a04_idempotency_fencing/README.md) · [`SOLUTION.md`](./solutions/a04_idempotency_fencing/SOLUTION.md) |
| **A05** | Transactional Outbox, Crash-Safe WAL Relay & Monotonic Idempotent Inbox (No Dual-Writes) | [`modules/a05_outbox_inbox`](./modules/a05_outbox_inbox/README.md) · [`SOLUTION.md`](./solutions/a05_outbox_inbox/SOLUTION.md) |
| **A06** | Resilience Engineering: `synctest` Full-Jitter Backoff, Circuit Breakers, Retry Budgets & DLQ | [`modules/a06_resilience_backpressure`](./modules/a06_resilience_backpressure/README.md) · [`SOLUTION.md`](./solutions/a06_resilience_backpressure/SOLUTION.md) |
| **A07** | Zero-Downtime Evolution: Versioned Event Envelopes, Multi-Hop Upcasters & Expand-Contract | [`modules/a07_zero_downtime_evolution`](./modules/a07_zero_downtime_evolution/README.md) · [`SOLUTION.md`](./solutions/a07_zero_downtime_evolution/SOLUTION.md) |
| **A08** | Agent-Ready Architecture: Hexagonal Ports/Adapters & Pure-Go `go/ast` Fitness Engine | [`modules/a08_agent_ready_architecture`](./modules/a08_agent_ready_architecture/README.md) · [`SOLUTION.md`](./solutions/a08_agent_ready_architecture/SOLUTION.md) |
| **A09** | Security Boundaries: Multi-Tenant AuthZ (IDOR), Constant-Time `hmac.Equal` & `os.OpenRoot` | [`modules/a09_security_boundaries`](./modules/a09_security_boundaries/README.md) · [`SOLUTION.md`](./solutions/a09_security_boundaries/SOLUTION.md) |
| **A10** | Distributed Chaos Simulator, W3C `traceparent` + Redacting `log/slog`, Alloc Budgets & RCA Capstone | [`modules/a10_chaos_tracing_capstone`](./modules/a10_chaos_tracing_capstone/README.md) · [`SOLUTION.md`](./solutions/a10_chaos_tracing_capstone/SOLUTION.md) |

---

## Repository Layout

```text
agentic-se-mastery-lab/
├── go.mod                          # Go 1.27 module — 0 third-party dependencies
├── README.md                       # Overview, quickstart & curriculum index
├── WORKSHOP.md                     # Deep handbook: skills, language ROI, dependency graph & rubrics
├── AGENTIC-PLAYBOOK.md             # Spec-first agentic workflow, harness patterns & AI diff audit guide
├── AGENTS.md                       # Spoiler-isolation & Go 1.27 coding-agent guardrails
├── docs/WORKSHOP.html              # Interactive clickable learning graph & localStorage progress tracker
├── go.ps1                          # PowerShell runner (-Check, -Module, -UseSolutions, -List, -OpenGuide)
├── .github/workflows/ci.yml        # Linux CI enforcing gofmt, go vet, 40/40 mutants & go test -race
├── scripts/
│   ├── eval_module.py              # Isolated 5-stage module evaluator
│   └── verify_all.py               # Verifies 10/10 non-vacuous starters + 10/10 solutions pass 5/5 gates
├── modules/                        # Learner workspaces (a01_spec_contracts .. a10_chaos_tracing_capstone)
│   └── aXX_<slug>/
│       ├── README.md               # Mental model, signatures, AI failure modes & eval command
│       ├── drill_a_core.go         # Cold-Turkey Core surface (AI OFF)
│       ├── drill_b_ai_audit.go     # Plausible flawed AI-generated Go component to audit & harden
│       ├── learner_test.go         # Learner adversarial test suite (must kill 4/4 mutants)
│       ├── acceptance_a_test.go    # Frozen acceptance oracle for Drill A
│       ├── acceptance_b_test.go    # Frozen adversarial audit oracle for Drill B
│       ├── runtime_check_test.go   # Gate 5 synctest/goroutineleak/AST/alloc/chaos invariants
│       └── seeded_bugs/
│           └── m1.go .. m4.go      # 4 subtle realistic Go mutants swapped in during Gate 4
└── solutions/                      # Spoiler-isolated reference code + deep rationale
    └── aXX_<slug>/
        ├── SOLUTION.md             # "Why Each Step" walkthrough + Mutant Autopsy + 5 Socratic Q&As
        ├── drill_a_core.go
        ├── drill_b_ai_audit.go
        └── learner_test.go
```

---

## The 5-Stage Automated Evaluation Gate

Running `.\go.ps1 -Module aXX` stages the package into an isolated temporary module (never mutating your workspace) and enforces all 5 gates:

1. **Gate 1 — Hygiene, `gofmt`, `go vet` & Anti-Cheat:** Enforces `gofmt`, zero `go vet` findings, and blocks `unsafe`, `//go:linkname`, `os.Exit`, and placeholder panics.
2. **Gate 2 — Build & Adversarial Learner Suite (`>= 4` tests):** Compiles cleanly and verifies your `learner_test.go` defines at least 4 tests/fuzz targets that pass on your implementation.
3. **Gate 3 — Frozen Acceptance Oracle (Drill A + Drill B):** Runs frozen `TestAcceptanceA_*` and `TestAcceptanceB_*` (with `-race` automatically enabled on Linux/macOS, CI, and whenever a local C compiler is present on Windows).
4. **Gate 4 — Seeded-Mutant Kill Rate (`100%`, 4/4):** Compiles each `seeded_bugs/m1.go`..`m4.go` cleanly first (proving every kill is behavioral, never a syntax error) and verifies your `learner_test.go` alone kills **4 out of 4** subtle mutants.
5. **Gate 5 — Runtime, Leak, Concurrency & Architectural Invariants:** Runs `TestRuntime_*` verifying Go 1.27 `encoding/json/v2` AST purity, `testing.F` fuzz presence, `testing/synctest` deterministic virtual time, `pprof.Lookup("goroutineleak")` zero leaks, 32-goroutine contention safety, WAL crash-reload durability, dogfooded `go/ast` architectural fitness, `os.OpenRoot` symlink/sibling-prefix attack defense, and `testing.AllocsPerRun` hot-path allocation budgets.

---

## Honesty Notes

- Passing all 10 modules proves strong mastery of **contract-driven design, automated verification harnesses, structured Go concurrency, single-to-multi-service reliability patterns (idempotency, fencing, transactional outbox/inbox, jittered retries, circuit breakers, DLQs, zero-downtime upcasters), AST architectural fitness, security boundary hardening, and deterministic chaos/trace RCA**.
- All distributed failure modes (crashes, duplicate/reordered deliveries, network partitions, zombie lease holders) are exercised deterministically in-process and on local temp files so the entire suite runs in seconds with zero infrastructure dependencies. Operating real multi-region Raft/Paxos clusters (etcd/CockroachDB), Kubernetes admission controllers, and production eBPF/OTel collectors builds directly on top of these exact invariants.
- On Windows without a local C compiler (`gcc`/`clang`), `eval_module.py` runs all 5 gates cleanly while noting `-race` is skipped locally; GitHub Actions CI (`.github/workflows/ci.yml` on `ubuntu-latest`) enforces `python3 scripts/verify_all.py --race` on every push and pull request.
