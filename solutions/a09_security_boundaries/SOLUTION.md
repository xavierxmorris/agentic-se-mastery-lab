# Module A09 · Reference Solution & Deep Walkthrough (`a09security`)

---

## 1. Mental Model: Why Trust Boundaries Fail Silently

Security defects rarely crash on happy-path tests because legitimate callers pass valid tenants, valid fresh signatures, valid relative filenames, and never grep audit logs for leaked secrets. Every security boundary must therefore be designed as a **default-deny choke point** verified by **adversarial negative tests**:

1. **Authentication != Authorization != Tenant Isolation:** Knowing *who* a principal is (`Authenticated`) and their *role* (`admin`) says nothing about *which tenant owns the object*. Tenant isolation must sit **above** role privileges on tenant-scoped resources.
2. **Signed != Fresh != Single-Use:** A valid HMAC proves message integrity and shared-secret knowledge at *some* point in history. Without a **symmetric freshness window** (`|now - ts| <= maxSkew`) and a **concurrency-safe replay cache** (`ts:lowercase_sig`), an attacker who captures one valid webhook can replay it forever.
3. **String Path Cleaning != OS Confinement:** String-level checks like `strings.HasPrefix(cleanFull, cleanRoot)` fail on sibling prefixes (`/data/exports_evil` begins with `/data/exports`) and cannot defend against TOCTOU symlink swaps. Go's **`os.OpenRoot`** delegates confinement to OS-level root-relative resolution (`openat` / handle traversal), blocking both `..` escapes and escaping symlinks atomically.
4. **Logs Are Untrusted Sinks:** Secrets and raw signatures must never enter audit strings or error values — once emitted, they replicate into log aggregators, tickets, and dashboards.

---

## 2. Step-by-Step Rationale

### Drill A (`drill_a_core.go`)

1. **`AuthorizeOrderAccess` (Default-Deny Order of Checks):**
   - Check AuthN first (`!actor.Authenticated || blank Subject || blank TenantID -> ErrUnauthenticated`) so unauthenticated probes receive a consistent authn failure.
   - Check tenant isolation second (`blank resource.TenantID || actor.TenantID != resource.TenantID -> ErrCrossTenantDenied`) **unconditionally for every role**, eliminating admin BOLA/IDOR.
   - Evaluate an explicit role-to-action allowlist (`switch actor.Role`), falling through to `ErrForbiddenAction` for any unknown role or unknown action.

2. **`SignWebhook`, `VerifyWebhook` & `ReplayCache`:**
   - **Canonical signing input:** `strconv.AppendInt` formats `<timestampUnix>.` onto a stack `[24]byte` buffer before writing the body into `hmac.New(sha256.New, secret)`. Binding the timestamp inside the MAC prevents attackers from mutating the timestamp header to bypass freshness checks.
   - **Decode before compare:** Decoding `sigHex` with `hex.DecodeString` and checking `len(gotMAC) == sha256.Size` converts the signature into raw 32-byte digests for constant-time **`hmac.Equal(gotMAC, expectedMAC)`**.
   - **Overflow-safe symmetric skew window:** Using unsigned subtraction (`uint64(max) - uint64(min) > uint64(maxSkewSec)`) prevents `int64` overflow even on adversarial extreme timestamps like `math.MinInt64`, and rejects both stale (past) and pre-dated (future) timestamps symmetrically.
   - **Atomic replay defense:** Only **after** cryptographic verification passes do we lock `ReplayCache.mu`, lazily evict expired entries (`nowUnix > exp`), check key `fmt.Sprintf("%d:%s", timestampUnix, strings.ToLower(sigHex))`, and record expiry `nowUnix + maxSkewSec`.
     - Checking *after* HMAC prevents unauthenticated attackers from filling the replay cache or poisoning a valid key.
     - Lowercasing `sigHex` prevents case-flip replay bypasses (`a1b2...` vs `A1B2...`), since `hex.DecodeString` accepts both cases.
     - Holding `sync.Mutex` across check-and-insert ensures that 16 concurrent goroutines delivering the same webhook yield **exactly 1 success and 15 `ErrReplayDetected`**.

3. **`ReadExportArtifact` (`os.OpenRoot` + Bounded Read):**
   - Reject `maxBytes <= 0` (`ErrArtifactTooLarge`) and empty/absolute `relPath` (`ErrPathTraversal`) upfront.
   - Open `root, err := os.OpenRoot(rootDir)` and `f, err := root.Open(relPath)`. Preserve `fs.ErrNotExist` and `fs.ErrPermission`, and wrap all root-escape / invalid-path errors with `ErrPathTraversal`.
   - Reject directories via `f.Stat().IsDir()`.
   - Bound memory allocation via `io.ReadAll(io.LimitReader(f, maxBytes+1))` (guarding `maxBytes == math.MaxInt64` against overflow). Reading at most `maxBytes+1` bytes detects oversized files in $O(\text{maxBytes})$ memory without risking OOM on multi-gigabyte artifacts.

### Drill B (`drill_b_ai_audit.go`)

`TenantExportGateway` becomes a thin, auditable security orchestrator:
- Copies `secret` defensively in `NewTenantExportGateway` and owns a private `*ReplayCache`.
- Composes the 3 hardened primitives in order:
  1. `AuthorizeOrderAccess(req.Actor, req.Resource, ActionExport)` — kills Flaw 1 (admin cross-tenant IDOR).
  2. `VerifyWebhook(g.secret, ..., g.replays)` — kills Flaw 2 (timing side-channel, missing skew, missing replay defense).
  3. `ReadExportArtifact(g.rootDir, req.RelPath, g.maxBytes)` — kills Flaw 3 (sibling-prefix `strings.HasPrefix` bypass, symlink escapes, unbounded `os.ReadFile`).
- Emits deterministic, redacted audit messages (`export_allowed ...` / `export_denied ...`) containing only safe metadata (`subject`, `tenant`, `order`, `bytes`, sentinel reason) — kills Flaw 4 (zero secret/signature leakage in both `auditMsg` and `error`).

---

## 3. Mutant Autopsy (`seeded_bugs/m1.go` .. `m4.go`)

| Mutant | Subtle Defect Injected | Why Happy-Path Tests Miss It | Adversarial Test That Kills It |
|---|---|---|---|
| **`m1.go`** | Skips tenant equality check when `actor.Role == "admin"`. | Same-tenant admin tests and cross-tenant viewer tests still pass! | `TestAuthZBlocksCrossTenantAdminIDOR`: tests an authenticated `"admin"` in `tenant-alpha` accessing `tenant-beta`'s order across read/cancel/export -> requires `ErrCrossTenantDenied`. |
| **`m2.go`** | Removes timestamp freshness skew check in `VerifyWebhook`. | Fresh signatures pass and tampered signatures still fail HMAC! | `TestWebhookRejectsStaleAndFutureTimestamps`: signs genuinely valid HMACs for `now - maxSkew - 5` and `now + maxSkew + 5` -> requires `ErrTimestampSkew`. |
| **`m3.go`** | Ignores `cache *ReplayCache` in `VerifyWebhook`. | Single-delivery tests and invalid-signature tests all pass! | `TestWebhookRejectsReplayedDelivery`: replays the exact same valid `(ts, sig)` (and uppercase variant) within the skew window -> requires `ErrReplayDetected`. |
| **`m4.go`** | Replaces `os.OpenRoot` with `os.Open(filepath.Join(rootDir, relPath))`. | In-root file reads and oversize checks still pass! | `TestReadExportArtifactBlocksTraversalAndOversize`: requests `../outside.txt` and `../exports_evil/secret.txt` -> requires `ErrPathTraversal`. |

---

## 4. Socratic Grilling (Test Your Mental Model)

### Q1. Why must we check `hmac.Equal` on decoded MAC bytes *before* inserting into `ReplayCache`?
<details><summary>Reveal Answer</summary>

Two reasons:
1. **Cache-flooding DoS:** If you recorded keys before verifying the HMAC, an unauthenticated attacker could send millions of random garbage signatures and exhaust memory in `ReplayCache`.
2. **Pre-poisoning attacks:** If keys were derived from a guessable prefix or timestamp before MAC verification, an attacker could inject colliding entries ahead of legitimate webhooks. Verifying the HMAC first ensures only authentic, secret-holding senders can allocate replay-cache entries.

</details>

### Q2. Why does `strings.HasPrefix(filepath.Clean(filepath.Join(root, rel)), filepath.Clean(root))` still fail even if you append `string(os.PathSeparator)`?
<details><summary>Reveal Answer</summary>

Appending `os.PathSeparator` closes the sibling-directory prefix bug (`/srv/exports` vs `/srv/exports_evil`), **but** string checks still fail against:
1. **Symlinks inside `root`:** A symlink `/srv/exports/report.csv -> /etc/shadow` has a lexical path starting with `/srv/exports/`, so `HasPrefix` approves it while `os.Open` follows the symlink outside the root.
2. **TOCTOU races:** Even `filepath.EvalSymlinks` followed by `os.Open` leaves a race window where a directory component can be swapped for a symlink between validation and open.

Go's `os.OpenRoot` resolves each path component relative to an open directory handle using OS confinement primitives, blocking both symlinks escaping the root and TOCTOU swaps atomically.

</details>

### Q3. Why does comparing two hex-encoded HMAC strings with `gotHex == expectedHex` leak information, and why does `hmac.Equal` stop it?
<details><summary>Reveal Answer</summary>

Standard string comparison (`==`) short-circuits on the **first differing byte**. An attacker who can measure response latency across many probes can discover the first matching byte, then the second, reducing an infeasible $2^{256}$ brute-force search to linear byte-by-byte recovery. `hmac.Equal` (backed by `crypto/subtle.ConstantTimeCompare`) XORs every byte pair and ORs the differences without early branching, taking the same time regardless of where the first mismatch occurs.

</details>

### Q4. Why must `ReplayCache` normalize `sigHex` with `strings.ToLower(sigHex)` when building the replay key?
<details><summary>Reveal Answer</summary>

`encoding/hex.DecodeString` accepts both lowercase (`a–f`) and uppercase (`A–F`) hexadecimal digits and decodes them to identical raw MAC bytes — so both pass `hmac.Equal`. If `ReplayCache` keyed on the raw `sigHex` string without normalizing case, an attacker could capture a valid lowercase webhook signature and replay it with uppercase letters (there are up to $2^{24}$ case variants of a single 64-hex SHA-256 signature!) to bypass replay detection.

</details>

### Q5. Why is `io.LimitReader(f, maxBytes+1)` strictly superior to checking `info.Size() > maxBytes` alone?
<details><summary>Reveal Answer</summary>

Checking `f.Stat().Size()` alone is vulnerable to:
1. **Concurrent growth (TOCTOU):** A file being appended to concurrently can report a small size at `Stat()` time and grow to gigabytes while being read.
2. **Special files / streams (FIFOs, `/proc` files):** `Stat().Size()` often reports `0` for non-regular streams even though reading yields unbounded bytes.

Reading through `io.LimitReader(f, maxBytes+1)` enforces an absolute hard cap on memory allocated by `io.ReadAll` regardless of what `Stat()` reported.

</details>
