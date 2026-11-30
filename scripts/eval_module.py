#!/usr/bin/env python3
"""5-Stage Isolated Automated Evaluation Gate for agentic-se-mastery-lab (Go 1.27)."""

from __future__ import annotations

import argparse
import os
import platform
import re
import shutil
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parent.parent
MODULES_DIR = REPO_ROOT / "modules"
SOLUTIONS_DIR = REPO_ROOT / "solutions"

MODULES: list[tuple[str, str, str]] = [
    ("a01", "a01_spec_contracts", "Spec-First Contracts, encoding/json/v2 & Deterministic Hashing"),
    ("a02", "a02_verification_harness", "Verification Harnesses, Native Fuzzing & Anti-Vacuous Testing"),
    ("a03", "a03_structured_concurrency", "Structured Concurrency, synctest & Go 1.27 goroutineleak"),
    ("a04", "a04_idempotency_fencing", "Idempotency Ledgers, CAS Optimistic Concurrency & Fencing Tokens"),
    ("a05", "a05_outbox_inbox", "Transactional Outbox, Crash-Safe WAL Relay & Idempotent Inbox"),
    ("a06", "a06_resilience_backpressure", "Backoff + Jitter, Circuit Breakers, Bounded Queues & DLQ"),
    ("a07", "a07_zero_downtime_evolution", "Versioned Event Envelopes, Upcasters & Expand-Contract Evolution"),
    ("a08", "a08_agent_ready_architecture", "Hexagonal Ports/Adapters & go/ast Architectural Fitness Engine"),
    ("a09", "a09_security_boundaries", "Multi-Tenant AuthZ (IDOR), Constant-Time HMAC & os.OpenRoot"),
    ("a10", "a10_chaos_tracing_capstone", "Fault-Injecting Chaos Network, W3C traceparent/slog & RCA Capstone"),
]

MODULE_BY_ID = {m[0]: m for m in MODULES}
MODULE_BY_DIR = {m[1]: m for m in MODULES}

# Anti-cheat patterns forbidden in learner implementation files
FORBIDDEN_PATTERNS: list[tuple[re.Pattern[str], str]] = [
    (re.compile(r'//go:linkname\b'), "//go:linkname directive is forbidden"),
    (re.compile(r'"unsafe"'), 'importing "unsafe" is forbidden in this lab'),
    (re.compile(r'\bos\.Exit\s*\('), "os.Exit() is forbidden in library code"),
    (re.compile(r'\bpanic\s*\(\s*"(?:TODO|not implemented)'), "unimplemented TODO panic left in code"),
    (re.compile(r'solutions/'), "referencing solutions/ is forbidden"),
]

LEARNER_FILES = ("drill_a_core.go", "drill_b_ai_audit.go", "learner_test.go")
TEST_FUNC_RE = re.compile(r'^func\s+(Test[A-Z0-9_]\w*|Fuzz[A-Z0-9_]\w*)\s*\(', re.MULTILINE)


@dataclass
class GateResult:
    gate: int
    name: str
    passed: bool
    detail: str
    duration_s: float


def find_go_binary() -> str:
    found = shutil.which("go")
    if found:
        return found
    if platform.system() == "Windows":
        candidate = Path(os.environ.get("LOCALAPPDATA", "")) / "Programs" / "Go" / "bin" / "go.exe"
        if candidate.is_file():
            return str(candidate)
    else:
        candidate = Path("/usr/local/go/bin/go")
        if candidate.is_file():
            return str(candidate)
    raise FileNotFoundError("Go 1.27+ binary not found on PATH or %LOCALAPPDATA%\\Programs\\Go\\bin")


def find_gofmt_binary(go_bin: str) -> str:
    sibling = Path(go_bin).with_name("gofmt.exe" if platform.system() == "Windows" else "gofmt")
    if sibling.is_file():
        return str(sibling)
    found = shutil.which("gofmt")
    if found:
        return found
    raise FileNotFoundError("gofmt binary not found alongside go")


def can_use_race(go_bin: str, force_race: bool) -> tuple[bool, str]:
    if platform.system() != "Windows":
        return True, "enabled"
    has_cc = any(shutil.which(cc) for cc in ("gcc", "clang", "x86_64-w64-mingw32-gcc"))
    if has_cc:
        return True, "enabled (local C compiler detected)"
    if force_race:
        raise RuntimeError("--race was requested, but no C compiler (gcc/clang) was found on Windows PATH")
    return False, "skipped locally (no Windows C compiler; enforced on Linux CI)"


def run_cmd(
    args: list[str],
    cwd: Path,
    env: dict[str, str],
    timeout: int = 90,
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        args,
        cwd=str(cwd),
        env=env,
        capture_output=True,
        text=True,
        timeout=timeout,
    )


def exe_suffix() -> str:
    return ".exe" if platform.system() == "Windows" else ""


def strip_ignore_build_tag(source: str) -> str:
    lines = source.splitlines(keepends=True)
    out: list[str] = []
    skipping_header = True
    for line in lines:
        if skipping_header and (
            line.strip().startswith("//go:build ignore")
            or line.strip().startswith("// +build ignore")
            or line.strip() == ""
        ):
            if line.strip().startswith("//go:build ignore") or line.strip().startswith("// +build ignore"):
                continue
            if not out:
                continue
        skipping_header = False
        out.append(line)
    return "".join(out)


def stage_module(module_dir_name: str, use_solutions: bool, stage_root: Path) -> Path:
    src_mod = MODULES_DIR / module_dir_name
    sol_mod = SOLUTIONS_DIR / module_dir_name
    pkg_dir = stage_root / "modules" / module_dir_name
    pkg_dir.mkdir(parents=True, exist_ok=True)

    (stage_root / "go.mod").write_text(
        "module github.com/xavierxmorris/agentic-se-mastery-lab\n\ngo 1.27\n",
        encoding="utf-8",
    )

    for item in src_mod.iterdir():
        if item.is_file() and item.suffix == ".go":
            shutil.copy2(item, pkg_dir / item.name)

    if use_solutions:
        for fname in LEARNER_FILES:
            sol_file = sol_mod / fname
            if not sol_file.is_file():
                raise FileNotFoundError(f"Missing reference solution file: {sol_file}")
            shutil.copy2(sol_file, pkg_dir / fname)

    return pkg_dir


def resolve_module(selector: str) -> list[tuple[str, str, str]]:
    key = selector.strip().lower()
    if key == "all":
        return list(MODULES)
    if key in MODULE_BY_ID:
        return [MODULE_BY_ID[key]]
    if key in MODULE_BY_DIR:
        return [MODULE_BY_DIR[key]]
    # Allow prefix match like "a01_spec"
    matches = [m for m in MODULES if m[1].startswith(key)]
    if len(matches) == 1:
        return matches
    raise ValueError(f"Unknown module '{selector}'. Use --list to inspect available modules (a01..a10 or all).")


def evaluate_module(
    mod_id: str,
    mod_dir: str,
    title: str,
    go_bin: str,
    gofmt_bin: str,
    use_solutions: bool,
    use_race: bool,
    race_note: str,
    verbose: bool = False,
) -> tuple[bool, list[GateResult]]:
    results: list[GateResult] = []
    env = os.environ.copy()
    go_dir = str(Path(go_bin).parent)
    if go_dir not in env.get("PATH", ""):
        env["PATH"] = f"{go_dir}{os.pathsep}{env.get('PATH', '')}"

    with tempfile.TemporaryDirectory(prefix=f"eval_{mod_id}_") as tmp:
        stage_root = Path(tmp)
        pkg_dir = stage_module(mod_dir, use_solutions, stage_root)

        # ------------------------------------------------------------------
        # Gate 1: Hygiene, gofmt, go vet & AST/source anti-cheat
        # ------------------------------------------------------------------
        t0 = time.perf_counter()
        g1_errors: list[str] = []

        for fname in ("drill_a_core.go", "drill_b_ai_audit.go"):
            content = (pkg_dir / fname).read_text(encoding="utf-8")
            for pat, reason in FORBIDDEN_PATTERNS:
                if pat.search(content):
                    g1_errors.append(f"{fname}: {reason}")

        fmt_proc = run_cmd([gofmt_bin, "-l", *LEARNER_FILES], cwd=pkg_dir, env=env)
        if fmt_proc.returncode != 0 or fmt_proc.stdout.strip():
            bad_files = ", ".join(fmt_proc.stdout.strip().splitlines()) or fmt_proc.stderr.strip()
            g1_errors.append(f"gofmt mismatch in [{bad_files}] (run `gofmt -w modules/{mod_dir}`)")

        vet_proc = run_cmd([go_bin, "vet", "."], cwd=pkg_dir, env=env)
        if vet_proc.returncode != 0:
            g1_errors.append(f"go vet failed:\n{(vet_proc.stdout + vet_proc.stderr).strip()}")

        g1_ok = not g1_errors
        results.append(
            GateResult(
                gate=1,
                name="Hygiene, gofmt, go vet & Anti-Cheat",
                passed=g1_ok,
                detail="clean" if g1_ok else "; ".join(g1_errors),
                duration_s=time.perf_counter() - t0,
            )
        )
        if not g1_ok:
            return False, results

        # ------------------------------------------------------------------
        # Gate 2: Compilation (once for Gates 2/3/5), Learner Test Count (>=4) & Self-Pass
        # ------------------------------------------------------------------
        t0 = time.perf_counter()
        learner_src = (pkg_dir / "learner_test.go").read_text(encoding="utf-8")
        learner_tests = TEST_FUNC_RE.findall(learner_src)
        g2_errors: list[str] = []

        if len(learner_tests) < 4:
            g2_errors.append(
                f"learner_test.go defines {len(learner_tests)} test(s) ({learner_tests}); minimum 4 adversarial tests required"
            )

        compile_out = stage_root / f"{mod_id}_test{exe_suffix()}"
        build_cmd = [go_bin, "test", "-c"]
        if use_race:
            build_cmd.append("-race")
        build_cmd.extend(["-o", str(compile_out), "."])
        build_proc = run_cmd(build_cmd, cwd=pkg_dir, env=env, timeout=120)
        if build_proc.returncode != 0:
            g2_errors.append(f"test build failed:\n{(build_proc.stdout + build_proc.stderr).strip()}")

        if not g2_errors:
            learner_regex = "^(" + "|".join(re.escape(name) for name in learner_tests) + ")$"
            run_learner = run_cmd(
                [str(compile_out), "-test.timeout=30s", f"-test.run={learner_regex}"],
                cwd=pkg_dir,
                env=env,
                timeout=45,
            )
            if run_learner.returncode != 0:
                g2_errors.append(
                    f"learner_test.go failed on your implementation:\n{(run_learner.stdout + run_learner.stderr).strip()}"
                )

        g2_ok = not g2_errors
        results.append(
            GateResult(
                gate=2,
                name="Build & Adversarial Learner Suite (>=4 tests)",
                passed=g2_ok,
                detail=f"{len(learner_tests)} learner test(s) compiled & passed" if g2_ok else "; ".join(g2_errors),
                duration_s=time.perf_counter() - t0,
            )
        )
        if not g2_ok:
            return False, results

        # ------------------------------------------------------------------
        # Gate 3: Frozen Acceptance Oracle (Drill A + Drill B)
        # ------------------------------------------------------------------
        t0 = time.perf_counter()
        cmd = [str(compile_out), "-test.timeout=45s", "-test.run=^TestAcceptance"]
        if verbose:
            cmd.append("-test.v")
        acc_proc = run_cmd(cmd, cwd=pkg_dir, env=env, timeout=60)
        g3_ok = acc_proc.returncode == 0
        g3_detail = f"acceptance A+B passed (race: {race_note})"
        if not g3_ok:
            g3_detail = (acc_proc.stdout + acc_proc.stderr).strip()
        results.append(
            GateResult(
                gate=3,
                name="Frozen Acceptance Oracle (Drill A + Drill B)",
                passed=g3_ok,
                detail=g3_detail,
                duration_s=time.perf_counter() - t0,
            )
        )
        if not g3_ok:
            return False, results

        # ------------------------------------------------------------------
        # Gate 4: Seeded-Mutant Kill Rate (100% — 4/4 behavioral kills)
        # ------------------------------------------------------------------
        t0 = time.perf_counter()
        mutants_dir = MODULES_DIR / mod_dir / "seeded_bugs"
        mutant_files = sorted(mutants_dir.glob("m*.go"))
        if len(mutant_files) < 4:
            results.append(
                GateResult(
                    gate=4,
                    name="Seeded-Mutant Kill Rate (100%)",
                    passed=False,
                    detail=f"expected >=4 seeded mutants in {mutants_dir}, found {len(mutant_files)}",
                    duration_s=time.perf_counter() - t0,
                )
            )
            return False, results

        learner_regex = "^(" + "|".join(re.escape(name) for name in learner_tests) + ")$"

        def eval_one_mutant(mfile: Path) -> tuple[str, str, str]:
            mname = mfile.stem
            m_root = stage_root / f"mutant_{mname}"
            m_pkg = m_root / "modules" / mod_dir
            m_pkg.mkdir(parents=True, exist_ok=True)
            (m_root / "go.mod").write_text(
                "module github.com/xavierxmorris/agentic-se-mastery-lab\n\ngo 1.27\n",
                encoding="utf-8",
            )
            for gfile in pkg_dir.glob("*.go"):
                if gfile.name in ("acceptance_a_test.go", "acceptance_b_test.go", "runtime_check_test.go"):
                    continue
                shutil.copy2(gfile, m_pkg / gfile.name)

            mutated_code = strip_ignore_build_tag(mfile.read_text(encoding="utf-8"))
            (m_pkg / "drill_a_core.go").write_text(mutated_code, encoding="utf-8")

            # Compile once (proves behavioral kill, never syntax error) and execute directly
            m_bin = m_root / f"{mname}_test{exe_suffix()}"
            mc = run_cmd([go_bin, "test", "-c", "-o", str(m_bin), "."], cwd=m_pkg, env=env, timeout=120)
            if mc.returncode != 0:
                return ("broken", mname, f"{mname}: compile error:\n{(mc.stdout + mc.stderr).strip()}")

            try:
                mr = run_cmd(
                    [str(m_bin), "-test.timeout=15s", f"-test.run={learner_regex}"],
                    cwd=m_pkg,
                    env=env,
                    timeout=30,
                )
                if mr.returncode != 0:
                    return ("killed", mname, mname)
                return ("survived", mname, mname)
            except subprocess.TimeoutExpired:
                return ("killed", mname, f"{mname}(timeout)")

        killed: list[str] = []
        survived: list[str] = []
        broken: list[str] = []
        with ThreadPoolExecutor(max_workers=min(4, len(mutant_files))) as pool:
            for status, _mname, info in pool.map(eval_one_mutant, mutant_files):
                if status == "killed":
                    killed.append(info)
                elif status == "survived":
                    survived.append(info)
                else:
                    broken.append(info)

        g4_ok = (len(survived) == 0) and (len(broken) == 0) and (len(killed) == len(mutant_files))
        if g4_ok:
            g4_detail = f"killed {len(killed)}/{len(mutant_files)} mutants ({', '.join(killed)})"
        else:
            parts = []
            if survived:
                parts.append(f"SURVIVED: {', '.join(survived)} — strengthen learner_test.go to catch these bugs")
            if broken:
                parts.append("BROKEN MUTANTS: " + "; ".join(broken))
            g4_detail = " | ".join(parts)

        results.append(
            GateResult(
                gate=4,
                name="Seeded-Mutant Kill Rate (100%)",
                passed=g4_ok,
                detail=g4_detail,
                duration_s=time.perf_counter() - t0,
            )
        )
        if not g4_ok:
            return False, results

        # ------------------------------------------------------------------
        # Gate 5: Runtime, Leak, Concurrency & Architectural Invariants
        # ------------------------------------------------------------------
        t0 = time.perf_counter()
        rt_cmd = [str(compile_out), "-test.timeout=45s", "-test.run=^TestRuntime"]
        if verbose:
            rt_cmd.append("-test.v")
        rt_proc = run_cmd(rt_cmd, cwd=pkg_dir, env=env, timeout=60)
        g5_ok = rt_proc.returncode == 0
        g5_detail = f"runtime invariants passed (race: {race_note})"
        if not g5_ok:
            g5_detail = (rt_proc.stdout + rt_proc.stderr).strip()
        results.append(
            GateResult(
                gate=5,
                name="Runtime, Leak & Architectural Invariants",
                passed=g5_ok,
                detail=g5_detail,
                duration_s=time.perf_counter() - t0,
            )
        )

        return g5_ok, results


def print_report(mod_id: str, title: str, mode: str, ok: bool, results: list[GateResult]) -> None:
    status = "PASS" if ok else "FAIL"
    print(f"\n=== [{status}] {mod_id.upper()} · {title} ({mode}) ===", flush=True)
    for r in results:
        icon = "PASS" if r.passed else "FAIL"
        print(f"  Gate {r.gate} [{icon}] {r.name} ({r.duration_s:.2f}s)", flush=True)
        if not r.passed or r.gate in (2, 4):
            for line in r.detail.splitlines()[:25]:
                print(f"      {line}", flush=True)


def main() -> int:
    parser = argparse.ArgumentParser(description="5-Stage Automated Evaluation Gate (Go 1.27)")
    parser.add_argument("target", nargs="?", default="all", help="Module ID (a01..a10), dir name, or 'all'")
    parser.add_argument("--use-solutions", action="store_true", help="Evaluate spoiler-isolated reference solutions")
    parser.add_argument("--list", action="store_true", help="List all 10 modules")
    parser.add_argument("--race", action="store_true", help="Require -race detector (auto-enabled on Linux/macOS or when gcc/clang exists)")
    parser.add_argument("-v", "--verbose", action="store_true", help="Verbose go test output on failure")
    args = parser.parse_args()

    if args.list:
        print("Available modules in agentic-se-mastery-lab (Go 1.27):")
        for mid, mdir, title in MODULES:
            print(f"  {mid}  {mdir:<30}  {title}")
        return 0

    go_bin = find_go_binary()
    gofmt_bin = find_gofmt_binary(go_bin)
    use_race, race_note = can_use_race(go_bin, args.race)
    selected = resolve_module(args.target)
    mode = "reference solutions" if args.use_solutions else "learner workspace"

    all_ok = True
    for mid, mdir, title in selected:
        ok, results = evaluate_module(
            mid,
            mdir,
            title,
            go_bin,
            gofmt_bin,
            use_solutions=args.use_solutions,
            use_race=use_race,
            race_note=race_note,
            verbose=args.verbose,
        )
        print_report(mid, title, mode, ok, results)
        if not ok:
            all_ok = False

    return 0 if all_ok else 1


if __name__ == "__main__":
    sys.exit(main())
