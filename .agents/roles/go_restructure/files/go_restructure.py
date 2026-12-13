#!/usr/bin/env python3
"""Run a Go structural rewrite via gofmt -r or rsc.io/rf from JSON on stdin."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any


class RestructureError(Exception):
    """Raised when a Go restructure request fails."""


RF_PKG = "rsc.io/rf@v0.0.0-20260710193434-85dbf8d53aee"


def _rf_cmd() -> list[str]:
    found = shutil.which("rf")
    return [found] if found else ["go", "run", RF_PKG]


def _run_cmd(cmd: list[str], cwd: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        cmd,
        cwd=str(cwd),
        text=True,
        capture_output=True,
        check=False,
    )


def _run_gofmt(
    root: Path, pattern: str, goal: str, paths: list[str], check: bool
) -> dict[str, Any]:
    rule = f"{pattern} -> {goal}"
    diff_proc = _run_cmd(["gofmt", "-d", "-r", rule, *paths], root)
    if diff_proc.stderr.strip():
        raise RestructureError(diff_proc.stderr.strip())
    if diff_proc.returncode != 0 and not diff_proc.stdout.strip():
        raise RestructureError(f"gofmt failed (rc {diff_proc.returncode})")
    if not diff_proc.stdout.strip():
        return {"changed": False, "diff": ""}
    if not check:
        apply_proc = _run_cmd(["gofmt", "-w", "-r", rule, *paths], root)
        if apply_proc.returncode != 0:
            raise RestructureError(apply_proc.stderr.strip() or apply_proc.stdout.strip())
    return {"changed": True, "diff": diff_proc.stdout}


def _run_rf(root: Path, script: str, check: bool) -> dict[str, Any]:
    rf = _rf_cmd()
    diff_proc = _run_cmd([*rf, "-diff", script], root)
    if diff_proc.returncode != 0:
        raise RestructureError(diff_proc.stderr.strip() or diff_proc.stdout.strip())
    if not diff_proc.stdout.strip():
        return {"changed": False, "diff": ""}
    if not check:
        apply_proc = _run_cmd([*rf, script], root)
        if apply_proc.returncode != 0:
            raise RestructureError(apply_proc.stderr.strip() or apply_proc.stdout.strip())
    return {"changed": True, "diff": diff_proc.stdout}


def run(req: dict[str, Any]) -> dict[str, Any]:
    root = Path(req.get("root") or Path.cwd()).resolve()
    check = bool(req.get("check", False))
    script = req.get("script")
    pattern = req.get("pattern")
    goal = req.get("goal")
    paths = [str(p) for p in (req.get("paths") or ["."])]

    if script:
        return _run_rf(root, str(script), check)
    if pattern and goal is not None:
        return _run_gofmt(root, str(pattern), str(goal), paths, check)
    raise RestructureError("provide either 'script' (rf) or 'pattern' + 'goal' (gofmt -r)")


def main() -> int:
    try:
        req = json.loads(sys.stdin.read())
        result = run(req)
    except Exception as exc:  # noqa: BLE001
        sys.stderr.write(f"go_restructure: {exc}\n")
        return 1
    sys.stdout.write(json.dumps(result) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
