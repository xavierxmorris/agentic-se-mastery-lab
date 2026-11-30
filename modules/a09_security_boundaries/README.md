# Module A09 · Security Boundaries: Multi-Tenant AuthZ (IDOR), Constant-Time HMAC & `os.OpenRoot`

**Package:** `a09security` · **Domain:** `OrderPulse` Tenant Export Guard, Signed Webhook Verifier & Confined Export Reader  
**Cadence:** 10m Mental Model · 35m Drill A (AI OFF) · 25m Drill B (AI Audit) · 15m 5-Stage Gate + Socratic Grilling

---

## 1. Mental Model & Agentic-Era ROI

Coding agents write clean, idiomatic happy-path handlers — and routinely leave behind the **four highest-impact backend security vulnerabilities**:

1. **Broken Object Level Authorization (BOLA / IDOR):** Checking `actor.Authenticated` and `actor.Role == "admin"`, while forgetting `actor.TenantID == resource.TenantID`. A tenant admin for Tenant A trivially exports Tenant B's orders.
2. **Non-Constant-Time MAC Comparison & Missing Replay/Freshness Defenses:** Comparing hex HMACs with `==` (leaking byte-prefix timing differences), omitting timestamp skew bounds (`|now - ts| <= maxSkew`), or forgetting a concurrency-safe replay cache (letting captured valid webhooks be replayed indefinitely).
3. **Broken Path Confinement (`strings.HasPrefix`):** Validating `strings.HasPrefix(filepath.Clean(filepath.Join(root, rel)), root)` fails against sibling prefixes (`/srv/exports` matches `/srv/exports_evil/secret.txt`) AND symlinks pointing outside the root. Go's **`os.OpenRoot`** solves this at the OS file-descriptor level (`openat` / path confinement).
4. **Credential & Signature Leakage in Audit Logs / Errors:** Embedding raw webhook secrets or raw signatures into error returns or audit strings turns observability logs into credential dumps.

---

## 2. Drill A — Cold-Turkey Core (`drill_a_core.go` + `learner_test.go`, AI OFF)

Implement the full contract in `drill_a_core.go` using **Go 1.27 stdlib only**:

### Sentinel Errors
- `ErrNotImplemented`, `ErrUnauthenticated`, `ErrCrossTenantDenied`, `ErrForbiddenAction`
- `ErrInvalidSignature`, `ErrTimestampSkew`, `ErrReplayDetected`
- `ErrPathTraversal`, `ErrArtifactTooLarge`

### Exported Surface & Invariants

1. **`AuthorizeOrderAccess(actor Principal, resource OrderResource, action Action) error`**
   - **Default-deny** multi-tenant authorization.
   - Reject `!actor.Authenticated`, blank `actor.Subject`, or blank `actor.TenantID` -> `ErrUnauthenticated`.
   - Reject blank `resource.TenantID` or `actor.TenantID != resource.TenantID` -> `ErrCrossTenantDenied`. **No role (not even `"admin"`) may bypass tenant isolation.**
   - Role permissions:
     - `"viewer"` -> `ActionRead`
     - `"operator"` -> `ActionRead`, `ActionCancel`
     - `"admin"` -> `ActionRead`, `ActionCancel`, `ActionExport`
   - Unknown roles or actions -> `ErrForbiddenAction`.

2. **`ReplayCache` (`NewReplayCache() *ReplayCache`), `SignWebhook`, `VerifyWebhook`**
   - `SignWebhook(secret []byte, timestampUnix int64, body []byte) string`: HMAC-SHA256 over `fmt.Sprintf("%d.", timestampUnix) + string(body)`, returned as lowercase hex.
   - `VerifyWebhook(secret []byte, timestampUnix int64, body []byte, sigHex string, nowUnix int64, maxSkewSec int64, cache *ReplayCache) error`:
     - Blank secret, blank `sigHex`, or invalid hex -> `ErrInvalidSignature`.
     - Symmetric freshness window `|nowUnix - timestampUnix| <= maxSkewSec` (and `maxSkewSec >= 0`) -> `ErrTimestampSkew`.
     - Constant-time raw digest comparison via **`hmac.Equal(gotMAC, expectedMAC)`** -> `ErrInvalidSignature` on mismatch (never poison the replay cache on invalid signatures!).
     - If `cache != nil`: mutex-protected lazy eviction of expired entries (`nowUnix > expiresAt`), then check & record key `fmt.Sprintf("%d:%s", timestampUnix, strings.ToLower(sigHex))` with expiry `nowUnix + maxSkewSec`; if already seen and unexpired -> `ErrReplayDetected`.

3. **`ReadExportArtifact(rootDir, relPath string, maxBytes int64) ([]byte, error)`**
   - `maxBytes <= 0` -> `ErrArtifactTooLarge`.
   - Blank `relPath` or absolute path (`filepath.IsAbs`) -> `ErrPathTraversal`.
   - Confine filesystem access via **`os.OpenRoot(rootDir)`** (`defer root.Close()`) and `root.Open(relPath)`. Map traversal / escape / outside-root errors cleanly to `ErrPathTraversal` (preserving `os.ErrNotExist` for legitimately missing in-root files).
   - Bound memory with `io.LimitReader(f, maxBytes+1)` — if `int64(len(data)) > maxBytes`, return `ErrArtifactTooLarge`.

### Adversarial Learner Tests (`learner_test.go`)
Write at least **4 `Test*` functions** (not starting with `TestAcceptance` or `TestRuntime`) that pass on your code and kill **4/4 seeded mutants** (`seeded_bugs/m1.go`..`m4.go`):
- `m1`: lets `"admin"` bypass tenant isolation (IDOR)
- `m2`: omits timestamp freshness skew check
- `m3`: skips `ReplayCache` check
- `m4`: replaces `os.OpenRoot` with unsafe `filepath.Join`

---

## 3. Drill B — Adversarial AI-Diff Audit (`drill_b_ai_audit.go`, AI ON / Review Mode)

Inspect `TenantExportGateway.HandleExport(req ExportRequest) ([]byte, string, error)` in `drill_b_ai_audit.go`. The plausible AI-generated starter hides **4 classic production vulnerabilities**:

1. **Cross-Tenant IDOR:** Checks `Authenticated` and `Role == "admin"` but forgets tenant ownership (`actor.TenantID == resource.TenantID`).
2. **Weak Webhook Verification:** Uses `!=` on hex strings instead of `hmac.Equal` and ignores timestamp skew & replay protection.
3. **Sibling-Prefix Traversal & Unbounded Read:** Uses `strings.HasPrefix(filepath.Clean(...), cleanRoot)` (bypassed by `../exports_evil/secret.txt` and symlinks) and `os.ReadFile` without enforcing `maxBytes`.
4. **Secret/Signature Leakage:** Prints `g.secret` and `req.WebhookSig` into `safeAuditMsg` and returned errors.

Refactor `TenantExportGateway` to compose your hardened Drill A primitives (`AuthorizeOrderAccess`, `VerifyWebhook` with an internal `*ReplayCache`, and `ReadExportArtifact`), emit clean secret-free audit logs, and eliminate every `strings.HasPrefix` path check (enforced by Gate 5 AST inspection).

---

## 4. Automated Evaluation Gate

Do **not** open `solutions/a09_security_boundaries/` until you have completed both drills.

```powershell
# Format & run all 5 evaluation gates
gofmt -w modules/a09_security_boundaries
.\go.ps1 -Module a09

# Cross-platform equivalent
python3 scripts/eval_module.py a09
```

Gate 5 (`runtime_check_test.go`) enforces:
- `go/ast` verification that `hmac.Equal` and `os.OpenRoot` are used and `strings.HasPrefix` is absent.
- Live filesystem sibling-prefix (`../root_evil/secret.txt`), nested traversal, symlink (when host permits), oversized artifact, and secret-redaction checks.
