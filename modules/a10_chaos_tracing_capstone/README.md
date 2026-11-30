# Module A10 · Chaos Network Simulator, W3C `traceparent` + Redacting `log/slog`, Allocation Budgets & `OrderPulse` RCA Capstone

**Package:** `a10capstone` · **Domain:** Full mini distributed `OrderPulse` pipeline over a deterministic fault-injecting chaos network with correlated redacted JSON logs & linear hot-path allocation discipline  
**Cadence:** 10m Mental Model · 35m Drill A (AI OFF) · 25m Drill B (AI Audit) · 15m 5-Stage Gate + Socratic Grilling

---

## 1. Mental Model & Agentic-Era ROI

Everything from `A01`–`A09` converges here. In production distributed systems, incidents rarely reproduce on a single clean local request — they emerge from **dropped packets, duplicate deliveries, out-of-order frames, transient network partitions, broken trace propagation, leaked credentials in logs, and quadratic memory blowups under load**:

1. **Deterministic Chaos Simulation (`ChaosTransport`):** Using seeded `math/rand/v2` (`rand.NewPCG`), you can reproduce drops, duplicates, reordering, and mid-flight partitions in milliseconds with zero external brokers.
2. **Strict W3C `traceparent` Correlation:** Distributed RCA requires strict `00-<32 lower hex>-<16 lower hex>-<2 lower hex>` parsing (rejecting all-zero TraceID/SpanID, uppercase hex, and unknown versions) and child-span creation that **preserves the parent `TraceID`** across async hops.
3. **Defense-in-Depth Redacting `log/slog`:** Wrapping `slog.NewJSONHandler` with a `ReplaceAttr` hook automatically scrubs any attribute whose key case-insensitively contains `"secret"`, `"token"`, `"password"`, `"authorization"`, or `"api_key"` — AND business code must still avoid passing raw secrets under alternate key names!
4. **Hot-Path Allocation Discipline (`testing.AllocsPerRun`):** Naive `out = out + line + "\n"` string concatenation looks harmless in a 3-record unit test and blows up to $O(N^2)$ heap churn under real incident batches.

---

## 2. Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`, AI OFF)

Implement the full contract in `drill_a_core.go` using **Go 1.27 stdlib only**:

### Sentinel Errors
- `ErrNotImplemented`, `ErrInvalidTraceparent`, `ErrNetworkDropped`, `ErrNetworkPartitioned`

### Exported Surface & Invariants

1. **W3C `TraceContext` & Context Propagation**
   - `ParseTraceparent(header string) (TraceContext, error)`: strict `00-<32 lower hex>-<16 lower hex>-<2 lower hex>`. Reject version != `"00"`, wrong lengths, non-hex or uppercase letters, all-zero `TraceID`, or all-zero `SpanID` with `ErrInvalidTraceparent`.
   - `(tc TraceContext) String() string`: canonical `00-<traceID>-<spanID>-01` (when `Sampled`) or `-00`.
   - `(tc TraceContext) NewChildSpan(rng *rand.Rand) TraceContext`: preserves exact `TraceID` and `Sampled`, generates a fresh non-zero 16-lowercase-hex `SpanID` via `math/rand/v2`.
   - `WithTrace(ctx, tc)` and `TraceFromContext(ctx)`.

2. **Redacting `log/slog` Telemetry**
   - `NewRedactingLogger(w io.Writer) *slog.Logger`: `slog.NewJSONHandler` with `ReplaceAttr` replacing values with `"[REDACTED]"` whenever the attribute key (case-insensitively) contains `"secret"`, `"token"`, `"password"`, `"authorization"`, or `"api_key"`.
   - `LogSpan(ctx, logger, msg, attrs...)`: automatically attaches `"trace_id"` and `"span_id"` from `ctx` (when present) alongside `attrs`.

3. **Deterministic `ChaosTransport`** (`NewChaosTransport(cfg ChaosConfig) *ChaosTransport`, concurrency-safe with `sync.Mutex`)
   - `SetPartitioned(p bool)`: toggles network partition state.
   - `Send(env Envelope) ([]Envelope, error)`:
     - Partitioned -> `nil, ErrNetworkPartitioned`.
     - `DropRate` roll -> `nil, ErrNetworkDropped`.
     - Otherwise emits `[env]` (or `[env, env]` when `DuplicateRate` triggers); when `Reorder` is true, buffers packets and emits reversed batches (with `Flush() []Envelope` draining any remaining buffered packets).

4. **`RunOrderPulsePipeline(ctx, orders, transport, logger, rng) (delivered []string, attempts int, err error)`**
   - Preserves parent `TraceID` from `ctx` (or mints a valid non-zero root trace if absent).
   - Sends each order with a child span and deterministic `EventID` over `transport` with bounded retries (respecting `ctx.Done()`, backing off briefly on `ErrNetworkPartitioned` so mid-run partitions can heal cleanly without goroutine/timer leaks).
   - Deduplicates received envelopes (including `transport.Flush()`) in an inbox keyed by `EventID`.
   - Logs correlated structured spans via `LogSpan` and returns **sorted unique delivered order IDs** and total send `attempts`.

### Adversarial Learner Tests (`learner_test.go`)
Write at least **4 `Test*` functions** (not starting with `TestAcceptance` or `TestRuntime`) that pass on your code and kill **4/4 seeded mutants** (`seeded_bugs/m1.go`..`m4.go`):
- `m1`: `ParseTraceparent` accepts all-zero `TraceID` or invalid version `"ff"`
- `m2`: `NewRedactingLogger` fails to redact `"api_key"` / `"authorization"` case-insensitively
- `m3`: `ChaosTransport.Send` delivers packets even while partitioned
- `m4`: `RunOrderPulsePipeline` skips inbox deduplication under `DuplicateRate > 0`

---

## 3. Drill B — Adversarial AI-Diff Audit (`drill_b_ai_audit.go`, AI ON / Review Mode)

Inspect `IncidentProcessor.ProcessAndSerialize(ctx, records)` in `drill_b_ai_audit.go`. The plausible AI-generated starter hides **4 realistic production incident defects**:

1. **Orphaned Distributed Traces:** Ignores `rec.Traceparent` and generates a brand-new random `TraceID` per record (and fails to reject invalid `Traceparent` headers!).
2. **Credential Leakage in Logs & Output:** Logs raw `rec.AuthHeader` under `"raw_auth_header"` (dodging the redactor!) AND embeds `"auth": rec.AuthHeader` in serialized JSONL output.
3. **$O(N^2)$ String Concatenation Blowup:** Accumulates `result = result + string(b) + "\n"` and allocates a `map[string]string` per record instead of writing into a pre-sized `strings.Builder` / `bytes.Buffer` with a typed struct.
4. **Ignored Cancellation:** Loops through the entire batch without checking `ctx.Err()`.

Harden `ProcessAndSerialize` so it preserves every valid `TraceID` via `ParseTraceparent` + `NewChildSpan`, never emits raw `AuthHeader` in logs or JSONL output, aborts immediately on `ctx.Err()`, and stays strictly linear under `testing.AllocsPerRun`.

---

## 4. Automated Evaluation Gate

Do **not** open `solutions/a10_chaos_tracing_capstone/` until you have completed both drills.

```powershell
# Format & run all 5 evaluation gates
gofmt -w modules/a10_chaos_tracing_capstone
.\go.ps1 -Module a10

# Cross-platform equivalent
python3 scripts/eval_module.py a10
```

Gate 5 (`runtime_check_test.go`) enforces:
- Full chaos convergence (`DropRate=0.25, DuplicateRate=0.40, Reorder=true` + mid-run partition & heal): 100% convergence, 0 duplicates, 0 lost orders.
- Structured JSON `slog` parsing verifying every span has valid correlated `trace_id` and zero leaked secrets/tokens.
- **`testing.AllocsPerRun`** allocation budget (200 records) + linear memory scaling check (`N=50` vs `N=400`).
- Go 1.27 **`pprof.Lookup("goroutineleak")`** check proving **0 leaked goroutines**.
