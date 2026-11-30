# Module A08 · Agent-Ready Architecture (`a08architecture`)

> **Theme**: Hexagonal Ports & Adapters + Automated `go/ast` Architectural Fitness Engine  
> **Domain**: Build a real Go `go/ast` static architectural fitness checker that prevents coding agents from tangling I/O, wall-clocks, swallowed errors, and God functions into domain cores — then refactor a messy AI-written `OrderApprovalService` until your own fitness engine certifies it with zero violations!  
> **Toolchain**: Go 1.27 standard library only (`go/ast`, `go/parser`, `go/token`, `cmp`, `slices`) — zero third-party dependencies.

---

## 1. Mental Model

Coding agents optimize for **local compilation and happy-path tests**, not long-term architectural hygiene. Left unguarded, an agent asked to "add an auto-approval limit and audit log" will happily:
- Import `"os"` inside your pure domain core and read `os.Getenv("AUTO_APPROVE_LIMIT")` directly, bypassing your `PolicyPort`.
- Call `time.Now()` directly instead of using an injected `Clock`, making replay and boundary tests flaky.
- Silence audit failures with `_ = s.audit.Record(...)` or an empty `if err != nil {}` block so the happy path looks green.
- Accumulate nested conditionals and compound boolean branches (`&&`/`||`) into an untestable God function.

In the agentic era, **architectural rules documented only in prose rot within a week**. You enforce them as **executable architectural fitness functions** running in CI via Go's first-class `go/parser` and `go/ast` packages:
- **Hexagonal Core Isolation (`ARCH001`, `ARCH002`)**: Domain packages depend only on pure types and **port interfaces** (`Clock`, `PolicyPort`, `AuditSink`). Concrete adapters (`os`, `net/http`, `database/sql`, real system clock) live outside the domain prefix.
- **Zero Swallowed Errors (`ARCH003`)**: Every error branch must handle or propagate the error; empty `if err != nil {}` blocks and `_ = call()` discards fail the build.
- **Cognitive Budget (`ARCH004`, `ARCH005`)**: Hard bounds on function line span and cyclomatic complexity force both humans and coding agents to decompose logic into small, pure, testable helpers.

---

## 2. File Map & Evaluation Rules

| File | Mode | Purpose |
|---|---|---|
| `drill_a_core.go` | **Drill A (Cold-Turkey Core, AI OFF)** | Implement `AnalyzeSources` using `go/parser` and `go/ast` for rules `ARCH001`–`ARCH005`. |
| `learner_test.go` | **Drill A (Adversarial Suite)** | Write `>= 4` `Test*` tests killing 4/4 seeded mutants (`m1`–`m4`). |
| `drill_b_ai_audit.go` | **Drill B (Agentic Audit, AI ON)** | Refactor `OrderApprovalService.Evaluate` to obey hexagonal ports, propagate all errors, and pass your own fitness engine! |
| `acceptance_a_test.go` | Frozen Oracle | Do not edit. Verifies `ARCH001`–`ARCH005`, domain scoping, and deterministic sorting. |
| `acceptance_b_test.go` | Frozen Oracle | Do not edit. Verifies `OrderApprovalService` decisions, port usage, validation, and error propagation. |
| `runtime_check_test.go` | Frozen Oracle | Do not edit. **Self-dogfooding gate**: reads `drill_b_ai_audit.go` from disk and runs your `AnalyzeSources` on it with strict limits! |
| `seeded_bugs/m1.go..m4.go` | Frozen Mutants | Do not edit. Behavioral mutants swapped in during Gate 4. |

---

## 3. Drill A Specification (`drill_a_core.go`)

### Sentinel Errors & Rule Constants
- `ErrNotImplemented`, `ErrParseFailed`
- `RuleForbiddenImport = "ARCH001"`
- `RuleWallClock = "ARCH002"`
- `RuleSwallowedError = "ARCH003"`
- `RuleFuncTooLong = "ARCH004"`
- `RuleCyclomaticTooHigh = "ARCH005"`

### `AnalyzeSources(files map[string]string, policy ArchPolicy) (FitnessReport, error)`

1. Iterate `files` in **deterministic sorted filename order**.
2. Parse each file with `parser.ParseFile(fset, name, src, parser.ParseComments)`; return a wrapped `ErrParseFailed` on syntax errors.
3. Determine `isDomain`: `true` if `len(policy.DomainPrefixes) == 0` OR filename starts with any prefix in `policy.DomainPrefixes`.
4. Evaluate all enabled rules:
   - **`ARCH001` (when `isDomain`)**: Inspect every `*ast.ImportSpec` (including aliased imports `sysos "os"` and blank imports `_ "database/sql"`). Flag any import path present in `policy.ForbiddenImports`.
   - **`ARCH002` (when `isDomain && policy.BanWallClock`)**: Track local identifiers bound to `"time"` (default `time`, custom alias `clk "time"`, and dot-import `. "time"`). Flag direct wall-clock `time.Now()` / `clk.Now()` / `Now()` calls — **without** flagging injected `Clock` port calls like `s.clock.Now()` or `c.Now()`!
   - **`ARCH003` (when `policy.BanSwallowedErrors`)**: Flag:
     1. Empty `if err != nil {}` blocks (`*ast.IfStmt` whose condition checks `err != nil` and whose `Body.List` is empty).
     2. Explicit blank assignment discarding a call expression (`*ast.AssignStmt` with `len(Lhs) == 1 && Lhs[0] == "_"` and `len(Rhs) == 1 && Rhs[0]` is `*ast.CallExpr`).
   - **`ARCH004` (when `policy.MaxFuncLines > 0`)**: Flag any `*ast.FuncDecl` (with non-nil body) whose inclusive line span `endLine - startLine + 1 > policy.MaxFuncLines`.
   - **`ARCH005` (when `policy.MaxCyclomatic > 0`)**: Compute cyclomatic complexity for each `*ast.FuncDecl` body:
     $$\text{complexity} = 1 + \#\text{IfStmt} + \#\text{ForStmt} + \#\text{RangeStmt} + \#\text{non-default CaseClause} + \#\text{non-default CommClause} + \#\text{BinaryExpr}(\&\& \text{ or } ||)$$
     Flag if `complexity > policy.MaxCyclomatic`.
5. Populate a non-empty `Message` and `Remediation` on every `Violation`.
6. Sort `Violations` by `(File, Line, Rule)` and set `Passed = len(Violations) == 0`.

---

## 4. Drill B Specification (`drill_b_ai_audit.go`)

Audit and refactor `OrderApprovalService.Evaluate(req ApprovalRequest) (ApprovalDecision, error)`:

- Validate ports (`clock`, `policy`, `audit`) are non-nil and `req` has non-blank `OrderID`, non-blank `TenantID`, and `AmountCents >= 0`.
- Query `maxCents, err := s.policy.MaxAutoApproveCents(req.TenantID)` — **propagate any error**, never read `os.Getenv`.
- Obtain timestamp via `now := s.clock.Now()` — **never call `time.Now()`**.
- Decision rules:
  - `req.RiskScore >= 80` -> `Approved: false, Reason: "high_risk"`
  - `req.AmountCents > maxCents` -> `Approved: false, Reason: "exceeds_limit"`
  - Otherwise -> `Approved: true, Reason: "auto_approved"`
- Record `AuditEntry{OrderID, TenantID, Decision: decision.Reason, At: now}` via `s.audit.Record(...)` — **propagate any error**.
- Keep helpers concise and low-complexity so **Gate 5 (`TestRuntime_SelfDogfoodingDrillBArchitecturalFitness`)** passes with **0 violations** under:
  - `ForbiddenImports: ["os", "net/http", "database/sql", "os/exec"]`
  - `BanWallClock: true`, `BanSwallowedErrors: true`
  - `MaxFuncLines: 45`, `MaxCyclomatic: 8`

---

## 5. Verification Commands

Run the 5-stage automated evaluation gate from the repository root:

```powershell
.\go.ps1 -Module a08
# or directly:
python scripts/eval_module.py a08
```

All 5 gates must pass:
1. Hygiene, `gofmt`, `go vet`, and anti-cheat checks
2. Compilation & `>= 4` passing adversarial tests in `learner_test.go`
3. Frozen Acceptance Oracle (`TestAcceptanceA_*` + `TestAcceptanceB_*`)
4. 100% Seeded-Mutant Kill Rate (`m1`–`m4` killed behaviorally by `learner_test.go`)
5. Self-Dogfooding Architectural Fitness Gate (`TestRuntime_*`: runs your own `AnalyzeSources` against `drill_b_ai_audit.go` on disk!)
