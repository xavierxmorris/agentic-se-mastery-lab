# AGENTS.md — Guardrails for Coding Agents in `agentic-se-mastery-lab`

This repository is a hands-on **Go 1.27 Software Engineering & Distributed Systems Mastery Lab** built for the agentic coding era. Every coding agent operating in this workspace MUST follow these rules.

## 1. Spoiler Isolation (Strict)
- **NEVER read, cite, copy from, or open anything under `solutions/`** while helping a learner work on `modules/aXX_<slug>/` unless the user explicitly asks to reveal a solution or audit the reference solutions themselves.
- **NEVER edit frozen verification files** (`acceptance_a_test.go`, `acceptance_b_test.go`, `runtime_check_test.go`, or `seeded_bugs/*.go`) to make a gate pass. Fix the implementation in `drill_a_core.go` or `drill_b_ai_audit.go` and the adversarial tests in `learner_test.go`.

## 2. Drill Modes
- **Drill A (`drill_a_core.go` + `learner_test.go`)**: Designed as a **Cold-Turkey Core (AI OFF)** exercise for the human learner. If asked for help during Drill A, give Socratic hints and invariant questions rather than dumping the full answer unless the learner explicitly requests a full walkthrough.
- **Drill B (`drill_b_ai_audit.go`)**: Designed as a **Spec-First Agentic Audit (AI ON)** exercise. Follow the module contract strictly, write or verify regression tests first, and eliminate every subtle distributed/concurrency/security defect without weakening checks.

## 3. Production Go 1.27 Engineering Standards
- Zero third-party runtime dependencies: use the Go 1.27 standard library (`encoding/json/v2`, `testing/synctest`, `runtime/pprof` `goroutineleak`, `log/slog`, `os.OpenRoot`, `crypto/hmac`, `math/rand/v2`, `go/ast`).
- Never suppress errors (`_ = ...`), never use `unsafe` or `//go:linkname`, never call `os.Exit` from library code, and never leave goroutines blocked after `ctx.Done()`.
- Always run `gofmt`, `go vet ./...`, and the 5-stage evaluation gate (`.\go.ps1 -Module aXX` or `python scripts/eval_module.py aXX`) before claiming a module is complete.
