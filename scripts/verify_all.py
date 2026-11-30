#!/usr/bin/env python3
"""End-to-end repository verifier:
1. Checks Go 1.27+ toolchain.
2. Proves all 10 starters compile cleanly and fail non-vacuously on BOTH Drill A and Drill B.
3. Proves all 10 reference solutions pass all 5 evaluation gates (including 40/40 mutant kills).
"""

from __future__ import annotations

import argparse
import os
import subprocess
import sys
import tempfile
from pathlib import Path

from eval_module import (
    MODULES,
    MODULES_DIR,
    SOLUTIONS_DIR,
    can_use_race,
    evaluate_module,
    exe_suffix,
    find_go_binary,
    find_gofmt_binary,
    print_report,
    run_cmd,
    stage_module,
)


def verify_go_version(go_bin: str) -> str:
    proc = subprocess.run([go_bin, "version"], capture_output=True, text=True, check=True)
    out = proc.stdout.strip()
    if "go1.27" not in out and "go1.28" not in out and "go1.29" not in out:
        raise RuntimeError(f"Expected Go 1.27+, got: {out}")
    return out


def verify_starter_non_vacuous(mod_id: str, mod_dir: str, go_bin: str) -> tuple[bool, str]:
    env = os.environ.copy()
    go_dir = str(Path(go_bin).parent)
    if go_dir not in env.get("PATH", ""):
        env["PATH"] = f"{go_dir}{os.pathsep}{env.get('PATH', '')}"

    with tempfile.TemporaryDirectory(prefix=f"starter_{mod_id}_") as tmp:
        stage_root = Path(tmp)
        pkg_dir = stage_module(mod_dir, use_solutions=False, stage_root=stage_root)

        # Compile once and execute directly for both Drill A and Drill B
        bin_path = stage_root / f"{mod_id}_starter_test{exe_suffix()}"
        comp = run_cmd([go_bin, "test", "-c", "-o", str(bin_path), "."], cwd=pkg_dir, env=env, timeout=120)
        if comp.returncode != 0:
            return False, f"starter failed to compile:\n{(comp.stdout + comp.stderr).strip()}"

        # Drill A acceptance must fail on starter
        acc_a = run_cmd([str(bin_path), "-test.timeout=20s", "-test.run=^TestAcceptanceA"], cwd=pkg_dir, env=env, timeout=30)
        if acc_a.returncode == 0:
            return False, "starter PASSED TestAcceptanceA unexpectedly (vacuous starter!)"

        # Drill B acceptance must fail on starter (flawed AI code must trigger failures)
        acc_b = run_cmd([str(bin_path), "-test.timeout=20s", "-test.run=^TestAcceptanceB"], cwd=pkg_dir, env=env, timeout=30)
        if acc_b.returncode == 0:
            return False, "starter PASSED TestAcceptanceB unexpectedly (flawed AI code must fail oracle!)"

        # Check required companion docs exist
        for doc in (MODULES_DIR / mod_dir / "README.md", SOLUTIONS_DIR / mod_dir / "SOLUTION.md"):
            if not doc.is_file():
                return False, f"missing required guide: {doc}"

        return True, "compiles cleanly; Drill A & Drill B fail non-vacuously; README + SOLUTION present"


def main() -> int:
    parser = argparse.ArgumentParser(description="Verify entire agentic-se-mastery-lab repository")
    parser.add_argument("--race", action="store_true", help="Require -race detector")
    args = parser.parse_args()

    go_bin = find_go_binary()
    gofmt_bin = find_gofmt_binary(go_bin)
    version = verify_go_version(go_bin)
    use_race, race_note = can_use_race(go_bin, args.race)

    print(f"Toolchain : {version}", flush=True)
    print(f"Race mode : {race_note}", flush=True)
    print("\n--- Phase 1: Verifying 10/10 Starters Compile & Fail Non-Vacuously ---", flush=True)

    starter_ok = True
    for mid, mdir, _ in MODULES:
        ok, detail = verify_starter_non_vacuous(mid, mdir, go_bin)
        tag = "OK" if ok else "FAIL"
        print(f"  [{tag}] {mid} ({mdir}): {detail}", flush=True)
        if not ok:
            starter_ok = False

    print("\n--- Phase 2: Verifying 10/10 Reference Solutions Through All 5 Gates ---", flush=True)
    solutions_ok = True
    passed_count = 0
    for mid, mdir, title in MODULES:
        ok, results = evaluate_module(
            mid,
            mdir,
            title,
            go_bin,
            gofmt_bin,
            use_solutions=True,
            use_race=use_race,
            race_note=race_note,
        )
        print_report(mid, title, "reference solutions", ok, results)
        if ok:
            passed_count += 1
        else:
            solutions_ok = False

    print(f"\nSummary: starters={'PASS' if starter_ok else 'FAIL'} | solutions={passed_count}/{len(MODULES)} passed all 5 gates")
    return 0 if (starter_ok and solutions_ok) else 1


if __name__ == "__main__":
    sys.exit(main())
