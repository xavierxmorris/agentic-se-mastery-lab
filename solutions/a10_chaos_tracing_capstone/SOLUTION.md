# Module A10 · Reference Solution & Deep Walkthrough (`a10capstone`)

---

## 1. Mental Model: Proving Distributed Reliability Before Production

Distributed reliability is not a checklist of library imports — it is a set of **measurable, reproducible runtime invariants**:

1. **Deterministic Fault Injection:** By isolating network hostility (`DropRate`, `DuplicateRate`, `Reorder`, `Partitioned`) behind a mutex-guarded `ChaosTransport` seeded with `math/rand/v2`'s `PCG`, every flaky production scenario becomes a deterministic unit test that runs in milliseconds.
2. **End-to-End Trace Lineage:** Every hop parses the incoming W3C `traceparent` strictly, mints a fresh child `SpanID`, and **never changes the parent `TraceID`**. When an order is retried, duplicated, or reordered, operators can reconstruct the exact causal timeline by querying one `trace_id`.
3. **Zero-Leak Observability:** A `slog.JSONHandler` with `ReplaceAttr` provides defense-in-depth redaction for known sensitive keys (`secret`, `token`, `password`, `authorization`, `api_key`), while business code never logs or serializes raw credentials under disguised keys (like `raw_auth_header`).
4. **Linear Hot-Path Memory & Leak-Free Concurrency:** Pre-sizing `strings.Builder` + streaming JSON directly via Go 1.27's `encoding/json/v2` `json.MarshalWrite` keeps serialization strictly $O(N)$ in both allocations and bytes, while checking `ctx.Done()` and stopping timers prevents goroutine leaks verified by Go 1.27's `pprof.Lookup("goroutineleak")`.

---

## 2. Step-by-Step Rationale

### Drill A (`drill_a_core.go`)

1. **Strict W3C `ParseTraceparent`, `String`, and `NewChildSpan`:**
   - Enforces exact 55-byte framing (`2 + 1 + 32 + 1 + 16 + 1 + 2`), literal `'-'` delimiters, version `"00"`, strictly lowercase hex (`'0'..'9'`, `'a'..'f'`), non-zero `TraceID`, and non-zero `SpanID`.
   - Extracts the `Sampled` bit from `flagsByte & 0x01` per the W3C Trace Context specification.
   - Formats `String()`, `SpanID`, and `TraceID` via stack-allocated fixed `[55]byte` / `[16]byte` / `[32]byte` buffers — fast, allocation-lean, and zero-dependency.
   - `NewChildSpan(rng)` loops until the generated `uint64` is non-zero and differs from the parent `SpanID`, preserving `TraceID` and `Sampled` verbatim.

2. **`NewRedactingLogger` & `LogSpan`:**
   - `ReplaceAttr` lowercases `a.Key` (and any enclosing `groups`) and replaces the value with `"[REDACTED]"` if any sensitive substring (`"secret"`, `"token"`, `"password"`, `"authorization"`, `"api_key"`) matches.
   - `LogSpan` safely handles `nil` logger / `nil` ctx, pulls `TraceFromContext(ctx)`, and prepends `"trace_id"` and `"span_id"` to structured JSON entries.

3. **`ChaosTransport` (`SetPartitioned`, `Send`, `Flush`):**
   - Guarded by `sync.Mutex` so concurrent healers (`SetPartitioned(false)`) and pipeline senders never data-race under `-race`.
   - Checks `t.partitioned` first (`ErrNetworkPartitioned`), then rolls `DropRate` (`ErrNetworkDropped`), then rolls `DuplicateRate` (emitting 1 or 2 copies).
   - When `Reorder` is enabled, buffers envelopes in `t.pending` and emits reversed batches once `len(t.pending) >= 2`; `Flush()` reverses and drains any trailing buffered envelope so no packet is stranded.

4. **`RunOrderPulsePipeline`:**
   - Preserves an incoming parent `TraceContext` from `ctx` or mints a valid non-zero root trace.
   - Assigns each order a deterministic `EventID` (`"evt-" + orderID`) reused across retries, and deduplicates every delivered envelope (from both `Send` and `Flush`) inside `seenEvents`.
   - On `ErrNetworkPartitioned`, waits `1ms` inside `select { case <-ctx.Done(): timer.Stop(); ...; case <-timer.C: }` — letting transient mid-run partitions heal cleanly while honoring immediate context cancellation with zero leaked timers or goroutines.
   - Sorts `delivered` via `slices.Sort` for deterministic output.

### Drill B (`drill_b_ai_audit.go`)

`IncidentProcessor.ProcessAndSerialize` eliminates all 4 defects in the AI starter:
1. **Trace Preservation & Validation:** Calls `ParseTraceparent(rec.Traceparent)` (returning wrapped `ErrInvalidTraceparent` on malformed inputs) and derives `child := parent.NewChildSpan(p.rng)` so `child.TraceID == parent.TraceID`.
2. **Zero Credential Leakage:** Never passes `rec.AuthHeader` to `LogSpan` (logs `"authorization", "[REDACTED]"`) and omits `AuthHeader` completely from `serializedIncident` — safe even when callers attach a plain non-redacting `slog.Logger`.
3. **Linear Allocation Discipline:** Pre-sizes `emitted := make([]TraceContext, 0, len(records))` and `var sb strings.Builder; sb.Grow(len(records) * 200)`, reuses a typed `serializedIncident` struct, and streams JSON directly into `&sb` with Go 1.27's `encoding/json/v2` `json.MarshalWrite(&sb, &row)` + `sb.WriteByte('\n')`. Zero $O(N^2)$ copies, zero per-record `map[string]string` heap allocations!
4. **Prompt Context Cancellation:** Checks `ctx.Err()` before starting and on every record iteration.

---

## 3. Mutant Autopsy (`seeded_bugs/m1.go` .. `m4.go`)

| Mutant | Subtle Defect Injected | Why Happy-Path Tests Miss It | Adversarial Test That Kills It |
|---|---|---|---|
| **`m1.go`** | `ParseTraceparent` accepts all-zero `TraceID` and version `"ff"`. | Valid `00-...` traceparents still parse and round-trip cleanly! | `TestParseTraceparentRejectsAllZeroTraceIDAndBadVersion`: feeds all-zero TraceID and version `"ff"` -> requires `ErrInvalidTraceparent`. |
| **`m2.go`** | `NewRedactingLogger` uses case-sensitive matching and omits `"api_key"` / `"authorization"`. | Lowercase `"secret"`, `"token"`, `"password"` still get redacted! | `TestRedactingLoggerMasksAPIKeyAndAuthorizationCaseInsensitively`: logs `"api_key"`, `"X_API_KEY"`, `"Authorization"` -> requires `"[REDACTED]"` and zero secret substrings. |
| **`m3.go`** | `ChaosTransport.Send` ignores `t.partitioned`. | Drop, duplicate, and reorder tests without partitions still pass! | `TestChaosTransportBlocksTrafficWhilePartitioned`: calls `SetPartitioned(true)` and sends -> requires `ErrNetworkPartitioned`. |
| **`m4.go`** | `RunOrderPulsePipeline` skips `seenEvents` inbox deduplication. | `DuplicateRate: 0` runs still return exact unique orders! | `TestOrderPulsePipelineDeduplicatesUnderDuplicatesAndReordering`: runs with `DuplicateRate: 1.0, Reorder: true` -> asserts exact unique sorted order count. |

---

## 4. Socratic Grilling (Test Your Mental Model)

### Q1. Why does the W3C Trace Context spec forbid all-zero `trace-id` and all-zero `parent-id` (`span-id`), and what breaks in practice if parsers accept them?
<details><summary>Reveal Answer</summary>

In OpenTelemetry and W3C Trace Context, all-zero IDs are reserved as sentinel values meaning "no active trace / uninitialized context." If a parser accepts `00-00000000000000000000000000000000-...-01` as valid, unrelated uninstrumented requests all collapse into a single giant mega-trace in tracing backends, destroying RCA isolation and triggering cardinality/storage blowups.

</details>

### Q2. Why is a redacting `slog.Logger` (`ReplaceAttr`) necessary *but not sufficient* to prevent credential leaks?
<details><summary>Reveal Answer</summary>

`ReplaceAttr` inspects attribute **keys** (and groups). As Drill B's starter demonstrated, if a developer or coding agent logs a credential under an unexpected key like `"raw_auth_header"` or formats it into the free-form log message string (`"failed auth for Bearer ..."`) — OR if a caller passes a plain `slog.Logger` — key-based redaction won't catch it. True defense-in-depth combines:
1. Never passing raw credentials into logs or serialized telemetry in business code, AND
2. Installing a redacting `slog.Handler` at the sink as a safety net.

</details>

### Q3. Why did Drill B's `result = result + string(b) + "\n"` blow up memory to $O(N^2)$ even though Go strings look simple?
<details><summary>Reveal Answer</summary>

Go `string` values are immutable. On iteration $k$ of a loop over $N$ records of length $L$, `result + line + "\n"` allocates a brand-new backing array of size $(k+1)L$ and copies all $kL$ existing bytes into it. Across $N$ records, total allocated and copied bytes equal $L \cdot \sum_{k=1}^{N} k = \frac{L \cdot N(N+1)}{2} = \Theta(N^2)$. Using a pre-sized `strings.Builder` (`sb.Grow(len(records) * estLineLen)`) allocates **once** and appends in amortized $O(1)$ per record — $\Theta(N)$ total bytes!

</details>

### Q4. Why must `RunOrderPulsePipeline` reuse the exact same `EventID` across retries instead of generating a fresh UUID per send attempt?
<details><summary>Reveal Answer</summary>

In a distributed network with drops, reordering, and partial acknowledgments, a packet can be delivered to the receiver even when the sender believes it was dropped or timed out. If the sender mints a *new* `EventID` on every retry, the receiver's idempotent inbox (`seenEvents[env.EventID]`) cannot recognize the retry as the same logical operation and will process the order twice. Stable caller-side idempotency keys (`EventID`) + receiver-side deduplication are both required for effectively-once effects.

</details>

### Q5. How does Go 1.27's `pprof.Lookup("goroutineleak")` detect leaked goroutines without false positives on live worker pools?
<details><summary>Reveal Answer</summary>

Go 1.27's `goroutineleak` profile leverages the **garbage collector's reachability graph**: a goroutine blocked on a concurrency primitive (channel send/receive, mutex, `sync.Cond`, etc.) is classified as leaked only when the synchronization object it is waiting on is **unreachable from any runnable goroutine or root** — meaning it is provably impossible for any active goroutine to ever unblock it. Live worker pools waiting on a channel still held by an active dispatcher are reachable and therefore do not trigger false positives.

</details>
