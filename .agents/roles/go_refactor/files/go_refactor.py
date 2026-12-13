#!/usr/bin/env python3
"""Run a Go refactoring (gopls / go fix) from a JSON request on stdin."""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
GO_POS = HERE / "go_pos.go"

CODEACTION_KINDS = {
    "extract": "refactor.extract.function",
    "extract_method": "refactor.extract.method",
    "extract_var": "refactor.extract.variable",
    "extract_const": "refactor.extract.constant",
    "inline": "refactor.inline",
    "remove_unused_param": "refactor.rewrite.removeUnusedParam",
    "invert_if": "refactor.rewrite.invertIf",
    "fill_struct": "refactor.rewrite.fillStruct",
    "fill_switch": "refactor.rewrite.fillSwitch",
    "fix_all": "source.fixAll",
}


class RefactorError(Exception):
    """Raised when a Go refactoring request fails."""


GOPLS_PKG = "golang.org/x/tools/gopls@v0.25.0"


def _gopls_cmd() -> list[str]:
    found = shutil.which("gopls")
    return [found] if found else ["go", "run", GOPLS_PKG]


def _run_cmd(cmd: list[str], cwd: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        cmd,
        cwd=str(cwd),
        text=True,
        capture_output=True,
        check=False,
    )


def _find_symbol_pos(root: Path, rel_path: str, symbol: str) -> str | None:
    proc = _run_cmd(["go", "run", str(GO_POS), symbol, rel_path], root)
    if proc.returncode != 0:
        raise RefactorError(proc.stderr.strip() or f"go_pos failed on {rel_path}")
    out = proc.stdout.strip()
    return out or None


def _renamed_spec(symbol: str, new_name: str) -> str:
    if ":" in symbol:
        prefix, _ = symbol.split(":", 1)
        return f"{prefix}:{new_name}"
    if "." in symbol:
        prefix, _ = symbol.split(".", 1)
        return f"{prefix}.{new_name}"
    return new_name


def _line_byte_span(root: Path, path: str, lines: str) -> tuple[bytes, int, int]:
    raw = (root / path).read_bytes()
    file_lines = raw.splitlines(keepends=True)
    parts = lines.split("-", 1)
    s_line = int(parts[0])
    e_line = int(parts[1]) if len(parts) == 2 else s_line
    if s_line < 1 or e_line < s_line or e_line > len(file_lines):
        raise RefactorError(f"lines {lines!r} out of range (1-{len(file_lines)})")
    s_off = sum(len(ln) for ln in file_lines[: s_line - 1])
    e_off = sum(len(ln) for ln in file_lines[:e_line])
    while e_off > s_off and raw[e_off - 1 : e_off] in (b"\r", b"\n"):
        e_off -= 1
    return raw, s_off, e_off


def _format_range(
    root: Path, path: str, lines: str, expr: str | None = None
) -> str:
    """Format '10', '10:5', '10-15', or lines+expr as gopls position/byte range."""
    if expr:
        raw, s_off, e_off = _line_byte_span(root, path, lines)
        needle = expr.encode("utf-8")
        segment = raw[s_off:e_off]
        count = segment.count(needle)
        if count != 1:
            raise RefactorError(
                f"expr {expr!r} matched {count} times on lines {lines!r}; must match once"
            )
        idx = segment.index(needle)
        return f"{path}:#{s_off + idx}-#{s_off + idx + len(needle)}"
    if "-" in lines:
        start, end = lines.split("-", 1)
        if ":" in start or ":" in end:
            start_pos = start if ":" in start else f"{start}:1"
            end_pos = end if ":" in end else f"{end}:1"
            return f"{path}:{start_pos}-{end_pos}"
        _raw, s_off, e_off = _line_byte_span(root, path, lines)
        return f"{path}:#{s_off}-#{e_off}"
    if ":" in lines:
        return f"{path}:{lines}"
    return f"{path}:{lines}:1"


def _do_rename(root: Path, req: dict[str, Any], check: bool) -> dict[str, Any]:
    gopls = _gopls_cmd()
    path = str(req["path"])
    symbol = req.get("symbol")
    to = req.get("to")
    if not symbol or not to:
        raise RefactorError("rename requires 'symbol' and 'to'")
    pos = _find_symbol_pos(root, path, str(symbol))
    if pos is None:
        if _find_symbol_pos(root, path, _renamed_spec(str(symbol), str(to))) is not None:
            return {"changed": False, "diff": ""}
        raise RefactorError(f"symbol {symbol!r} not found in {path}")
    leaf = str(symbol).split(":")[-1].split(".")[-1]
    if leaf == str(to):
        return {"changed": False, "diff": ""}

    diff_proc = _run_cmd([*gopls, "rename", "-d", f"{path}:{pos}", str(to)], root)
    if diff_proc.returncode != 0:
        raise RefactorError(diff_proc.stderr.strip() or diff_proc.stdout.strip())
    if not diff_proc.stdout.strip():
        return {"changed": False, "diff": ""}
    if not check:
        apply_proc = _run_cmd([*gopls, "rename", "-w", f"{path}:{pos}", str(to)], root)
        if apply_proc.returncode != 0:
            raise RefactorError(apply_proc.stderr.strip() or apply_proc.stdout.strip())
    return {"changed": True, "diff": diff_proc.stdout}


def _do_imports(root: Path, req: dict[str, Any], check: bool) -> dict[str, Any]:
    gopls = _gopls_cmd()
    path = str(req["path"])
    diff_proc = _run_cmd([*gopls, "imports", "-d", path], root)
    if diff_proc.returncode != 0:
        raise RefactorError(diff_proc.stderr.strip() or diff_proc.stdout.strip())
    if not diff_proc.stdout.strip():
        return {"changed": False, "diff": ""}
    if not check:
        apply_proc = _run_cmd([*gopls, "imports", "-w", path], root)
        if apply_proc.returncode != 0:
            raise RefactorError(apply_proc.stderr.strip() or apply_proc.stdout.strip())
    return {"changed": True, "diff": diff_proc.stdout}


def _do_modernize(root: Path, req: dict[str, Any], check: bool) -> dict[str, Any]:
    target = str(req["path"])
    diff_proc = _run_cmd(["go", "fix", "-diff", target], root)
    if diff_proc.returncode == 0 and not diff_proc.stdout.strip():
        return {"changed": False, "diff": ""}
    if not diff_proc.stdout.strip() and diff_proc.stderr.strip():
        raise RefactorError(diff_proc.stderr.strip())
    if not check:
        apply_proc = _run_cmd(["go", "fix", target], root)
        if apply_proc.returncode != 0:
            raise RefactorError(apply_proc.stderr.strip() or apply_proc.stdout.strip())
    return {"changed": True, "diff": diff_proc.stdout}


def _codeaction_target(
    op: str, root: Path, path: str, req: dict[str, Any]
) -> str | None:
    symbol = req.get("symbol")
    if symbol:
        pos = _find_symbol_pos(root, path, str(symbol))
        if pos is None:
            if op == "remove_unused_param":
                return None
            raise RefactorError(f"symbol {symbol!r} not found in {path}")
        return f"{path}:{pos}"
    lines = req.get("lines")
    if lines:
        return _format_range(root, path, str(lines), req.get("expr"))
    return path


_EXTRACTED_FUNC_RE = re.compile(
    r"^\+func\s+(?:\([^)]*\s+\*?([A-Za-z_]\w*)(?:\[[^\]]+\])?\)\s+)?([A-Za-z_]\w*)\(",
    re.MULTILINE,
)


def _extracted_symbol(diff: str) -> str | None:
    match = _EXTRACTED_FUNC_RE.search(diff)
    if not match:
        return None
    recv, name = match.group(1), match.group(2)
    return f"{recv}.{name}" if recv else name


def _apply_codeaction(
    gopls: list[str], op: str, root: Path, target: str, req: dict[str, Any]
) -> None:
    kind = CODEACTION_KINDS[op]
    path = str(req["path"])
    apply_proc = _run_cmd(
        [*gopls, "codeaction", f"-kind={kind}", "-exec", "-w", target], root
    )
    if apply_proc.returncode != 0:
        raise RefactorError(apply_proc.stderr.strip() or apply_proc.stdout.strip())
    extracted = req.get("_extracted")
    if op in ("extract", "extract_method") and req.get("to") and extracted:
        new_pos = _find_symbol_pos(root, path, str(extracted))
        if new_pos is not None:
            _run_cmd([*gopls, "rename", "-w", f"{path}:{new_pos}", str(req["to"])], root)


def _do_codeaction(
    op: str, root: Path, req: dict[str, Any], check: bool
) -> dict[str, Any]:
    gopls = _gopls_cmd()
    path = str(req["path"])
    kind = CODEACTION_KINDS[op]
    if op in ("extract", "extract_method") and req.get("to"):
        if _find_symbol_pos(root, path, str(req["to"])) is not None:
            return {"changed": False, "diff": ""}
    target = _codeaction_target(op, root, path, req)
    if target is None:
        return {"changed": False, "diff": ""}
    diff_proc = _run_cmd(
        [*gopls, "codeaction", f"-kind={kind}", "-exec", "-d", target], root
    )
    if diff_proc.returncode != 0:
        msg = (diff_proc.stderr or diff_proc.stdout).strip()
        if "no matching code action" in msg.lower():
            return {"changed": False, "diff": ""}
        raise RefactorError(msg)
    if not diff_proc.stdout.strip():
        return {"changed": False, "diff": ""}
    if not check:
        if op in ("extract", "extract_method") and req.get("to"):
            req = {**req, "_extracted": _extracted_symbol(diff_proc.stdout)}
        _apply_codeaction(gopls, op, root, target, req)
    return {"changed": True, "diff": diff_proc.stdout}


def run(req: dict[str, Any]) -> dict[str, Any]:
    op = str(req.get("op") or "").strip()
    root = Path(req.get("root") or Path.cwd()).resolve()
    check = bool(req.get("check", False))
    if op == "rename":
        return _do_rename(root, req, check)
    if op == "imports":
        return _do_imports(root, req, check)
    if op == "modernize":
        return _do_modernize(root, req, check)
    if op in CODEACTION_KINDS:
        return _do_codeaction(op, root, req, check)
    raise RefactorError(f"unknown op: {op!r}")


def main() -> int:
    try:
        req = json.loads(sys.stdin.read())
        result = run(req)
    except Exception as exc:  # noqa: BLE001
        sys.stderr.write(f"go_refactor: {exc}\n")
        return 1
    sys.stdout.write(json.dumps(result) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
