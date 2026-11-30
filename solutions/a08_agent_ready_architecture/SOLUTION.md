# Solution Walkthrough · Module A08 (`a08_agent_ready_architecture`)

## 1. Mental Model: Executable Architectural Fitness for Agentic Teams

Hexagonal Architecture (Ports & Adapters) separates **pure domain policy** from **volatile external infrastructure** (environment variables, wall clocks, HTTP clients, SQL drivers, subprocesses). In an agentic workflow, prose guidelines in a wiki cannot stop an LLM from taking shortcuts when trying to turn a test green.

An **AST-based architectural fitness function** (`go/parser` + `go/ast`) turns those invariants into fast, zero-dependency, deterministic CI checks that return exact `File:Line`, `Rule`, `Message`, and actionable `Remediation` text — feedback that both humans and coding agents can immediately act upon.

---

## 2. Drill A Step-by-Step Rationale (`drill_a_core.go`)

### 2.1 Deterministic Parsing & Domain Prefix Scoping
- Collect map keys from `files` and sort them with `slices.Sort(names)` before parsing, guaranteeing deterministic traversal and error reporting.
- Parse each file with `parser.ParseFile(fset, name, src, parser.ParseComments)` and wrap parse errors with `ErrParseFailed`.
- Compute `isDomain`: if `len(policy.DomainPrefixes) == 0`, every file is checked as domain code; otherwise match normalized path prefixes (`strings.ReplaceAll(..., "\\", "/")` handles Windows and POSIX paths uniformly). Infrastructure adapters outside `DomainPrefixes` are allowed to import `"os"`, `"net/http"`, or call `time.Now()`.

### 2.2 `ARCH001` — Forbidden Imports (Including Aliased & Blank Imports)
- Iterate `file.Imports` and unquote `imp.Path.Value` with `strconv.Unquote`.
- **Do not filter on `imp.Name == nil`**: whether imported as `"os"`, `sysos "os"`, `. "os"`, or `_ "database/sql"`, the underlying package dependency in `imp.Path.Value` still couples the domain core to forbidden infrastructure.

### 2.3 `ARCH002` — Wall-Clock Detection Without False Positives on `Clock` Ports
- A pure domain file legitimately imports `"time"` to reference the value type `time.Time` (e.g., `Clock interface { Now() time.Time }`) while calling `s.clock.Now()` or `c.Now()`.
- `collectTimeAliases(file)` inspects `file.Imports` for path `"time"` and records every local package identifier bound to it (`"time"` for default import, custom alias `clk` for `import clk "time"`, or `dotTimeImport = true` for `import . "time"`).
- During `ast.Inspect`, a `*ast.CallExpr` triggers `ARCH002` **only** when:
  - `call.Fun` is `*ast.SelectorExpr` whose receiver `X` is an `*ast.Ident` present in `timeAliases` and `Sel.Name == "Now"`, OR
  - `dotTimeImport` is true and `call.Fun` is `*ast.Ident{Name: "Now"}`.
- Calls to `s.clock.Now()` (where `X` is `*ast.SelectorExpr`) or `c.Now()` (where `c` is not a `"time"` package alias) produce zero false positives.

### 2.4 `ARCH003` — Swallowed Errors
- Walk the AST once checking two high-signal defect shapes:
  1. **Empty `if err != nil {}` block**: `*ast.IfStmt` with `len(Body.List) == 0` and `isErrNotNilCond(Cond)` (unwrapping parentheses and checking `*ast.BinaryExpr` with `Op == token.NEQ` comparing `nil` against `err` / `*Err` / `err*`).
  2. **Explicit blank discard of a call**: `*ast.AssignStmt` with `len(Lhs) == 1 && len(Rhs) == 1`, LHS `*ast.Ident{Name: "_"}`, and RHS `*ast.CallExpr`.

### 2.5 `ARCH004` & `ARCH005` — Function Line Span & Cyclomatic Complexity
- Iterate `file.Decls` for `*ast.FuncDecl` with non-nil `Body`:
  - **Line span**: `fset.Position(fn.End()).Line - fset.Position(fn.Pos()).Line + 1`.
  - **Cyclomatic complexity**: Start at `1`, then walk `fn.Body` adding `+1` for each:
    - `*ast.IfStmt`
    - `*ast.ForStmt`
    - `*ast.RangeStmt`
    - `*ast.CaseClause` with `len(List) > 0` (excluding `default:`)
    - `*ast.CommClause` with `Comm != nil` (excluding `default:`)
    - `*ast.BinaryExpr` with `Op == token.LAND || Op == token.LOR` (`&&` and `||` short-circuit branches!)
- Finally sort `violations` with `slices.SortFunc` by `(File, Line, Rule, Message)` and set `Passed = len(violations) == 0`.

---

## 3. Drill B Step-by-Step Rationale (`drill_b_ai_audit.go`)

The AI-generated starter violated all 4 architectural boundaries:
1. Imported `"os"` and `"strconv"` to read `os.Getenv("AUTO_APPROVE_LIMIT")`, silently bypassing `s.policy` (`ARCH001` + behavioral failure).
2. Called `time.Now()` directly instead of `s.clock.Now()`, breaking deterministic time (`ARCH002` + behavioral failure).
3. Contained an empty `if err != nil {}` block and `_ = s.audit.Record(...)`, silently hiding parse and audit write failures (`ARCH003` + behavioral failure).
4. Packed redundant compound conditions (`if ... || (... && ...)`) into `Evaluate`, pushing cyclomatic complexity above `MaxCyclomatic = 8` (`ARCH005`).

The reference solution removes `"os"` and `"strconv"` entirely (importing only `"errors"`, `"strings"`, and `"time"` for `time.Time`), delegates every external dependency to its port (`s.policy`, `s.clock`, `s.audit`), propagates every error, and decomposes logic into three tiny focused helpers:
- `validatePorts()` (complexity 4, 6 lines)
- `validateApprovalRequest(req)` (complexity 4, 12 lines)
- `decideApproval(req, maxCents, now)` (complexity 3, 9 lines)
- `Evaluate(req)` (complexity 5, 25 lines)

All functions stay comfortably within `MaxFuncLines: 45` and `MaxCyclomatic: 8`, so Gate 5's self-dogfooding check certifies `drill_b_ai_audit.go` with **0 violations**.

---

## 4. Mutant Autopsy (`seeded_bugs/m1.go` – `m4.go`)

| Mutant | Injected Defect | Why It Happens in Real Code | Killed By (`learner_test.go`) |
|---|---|---|---|
| **`m1.go`** | `checkForbiddenImports` skips any import where `imp.Name != nil`. | Writing `if imp.Name != nil` incorrectly or inspecting package name instead of `imp.Path.Value` lets aliased `sysos "os"` or blank `_ "database/sql"` bypass policy. | `TestLearner_ForbiddenImportCatchesAliasedAndBlankImports` tests `import sysos "os"` in `domain/`. |
| **`m2.go`** | Omits `ARCH002` wall-clock check completely. | Unchecked `time.Now()` leaks non-determinism into domain logic, causing midnight/timezone/DST flakes and untestable replays. | `TestLearner_WallClockDetectsTimeNowPlainAndAliased` asserts both `time.Now()` and aliased `clk.Now()` trigger `ARCH002` while `Clock.Now()` passes. |
| **`m3.go`** | Omits empty `if err != nil {}` detection (only catches `_ = call()`). | Partial linters catch `_ = fn()` while missing empty error branches inserted by agents to "silence" unused `err` compiler warnings. | `TestLearner_SwallowedErrorCatchesEmptyIfBlockAndBlankAssign` checks both patterns explicitly and expects 2 violations. |
| **`m4.go`** | Omits `&&`/`||` binary operators in `computeCyclomatic`. | Counting only control statements (`if`/`for`/`switch`) lets someone pack 10 short-circuit boolean conditions into a single `if` statement to game complexity limits. | `TestLearner_CyclomaticCountsBooleanAndOrOperators` builds a single `if a && b || c && d || e` (complexity 6 vs `MaxCyclomatic: 4`). |

---

## 5. Socratic Grilling Q&As

### Q1: Why did `drill_b_ai_audit.go` still import `"time"` even though `BanWallClock: true` is enabled? Isn't `"time"` forbidden?
<details><summary>Reveal Answer</summary>

`"time"` provides pure value types (`time.Time`, `time.Duration`) that belong in domain models and port interfaces (`Clock interface { Now() time.Time }`). The non-deterministic side effect is specifically reading the ambient **wall clock** (`time.Now()`), not holding a `time.Time` value. Distinguishing package imports (`ARCH001`) from ambient side-effect calls (`ARCH002`) keeps domain signatures idiomatic Go without sacrificing determinism.

</details>

### Q2: Why does cyclomatic complexity count `&&` and `||` operators as well as `if`/`for`/`case` statements?
<details><summary>Reveal Answer</summary>

In Go, `&&` and `||` are **short-circuit control-flow branches**: `if a && b || c` creates three independent decision edges in the control-flow graph and requires distinct test paths to cover every branch outcome. Excluding boolean operators allows hiding arbitrarily complex decision trees inside one giant `if` condition while falsely reporting complexity `2`.

</details>

### Q3: Why shouldn't `default:` in a `switch` or `select` increment cyclomatic complexity?
<details><summary>Reveal Answer</summary>

McCabe's cyclomatic complexity counts **linearly independent execution paths** ($E - N + 2P$). A `switch` with two explicit cases (`case 1`, `case 2`) already has 3 paths: match case 1, match case 2, or fall through (whether or not an explicit `default:` block is written). Counting `default:` would artificially penalize writing explicit safe fallback handlers.

</details>

### Q4: What are the limitations of pure syntactic `go/ast` checking compared to full `go/types` type-checking?
<details><summary>Reveal Answer</summary>

Pure `go/ast` is blazing fast and works on standalone source strings without needing full module resolution or compiled dependencies, making it ideal for fast local/CI fitness gates. Its trade-off is lack of full type information: for instance, `go/ast` cannot prove whether a function called in `_ = fn()` returns an `error` vs a `string` (only that a call's return value was discarded), nor resolve shadowed local variables named `time`. For stricter semantic checks (like detecting discarded `error`-typed values specifically), teams graduate to `go/types` + `golang.org/x/tools/go/analysis`.

</details>

### Q5: Why is self-dogfooding (`TestRuntime_SelfDogfoodingDrillBArchitecturalFitness`) such an effective guardrail when working with coding agents?
<details><summary>Reveal Answer</summary>

Because coding agents naturally optimize toward passing tests! When architectural invariants (forbidden imports, wall-clock bans, zero swallowed errors, complexity budgets) are compiled into the test suite itself and emit precise `file:line + Remediation` diagnostics, the agent's own edit-test feedback loop **automatically converges toward clean hexagonal code** instead of drifting toward shortcuts.

</details>
