#!/usr/bin/env python3
"""text_replace: replace exact literal bytes in files, once, idempotently.

Supports:
  text_replace.py --batch  (reads {"mode": ..., "edits": [...], "validate": ...} JSON on stdin)
  text_replace.py --json   (reads one edit JSON object on stdin)
  text_replace.py PATH OLD_FILE NEW_FILE check|apply
"""

from __future__ import annotations

import json
import os
import shlex
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Any


class TextReplaceError(RuntimeError):
    """Raised when an edit cannot be loaded, matched, or validated."""


def _validate_file(tmp_path: Path, validate: str, raw_path: str) -> None:
    if "%s" not in validate:
        raise TextReplaceError(f"{raw_path}: validate command must include %s")
    cmd = [str(tmp_path) if part == "%s" else part.replace("%s", str(tmp_path)) for part in shlex.split(validate)]
    proc = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise TextReplaceError(f"{raw_path}: validate failed ({validate}): {detail}")


def _write_atomic(path: Path, data: bytes, validate: str | None = None, raw_path: str = "", apply: bool = True) -> None:
    """Validate and write data atomically while preserving symlinks and permissions."""
    target = path.resolve()
    fd, tmp_name = tempfile.mkstemp(dir=target.parent, suffix=target.suffix)
    tmp_path = Path(tmp_name)
    replaced = False
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
        if validate:
            _validate_file(tmp_path, validate, raw_path or str(path))
        if apply:
            shutil.copymode(target, tmp_path)
            tmp_path.replace(target)
            replaced = True
    finally:
        if not replaced and tmp_path.exists():
            tmp_path.unlink()


def _load_edit_bytes(edit: dict[str, Any]) -> tuple[str, bytes, bytes, str, str | None]:
    raw_path = edit.get("path")
    if not isinstance(raw_path, str) or not raw_path:
        raise TextReplaceError("text_replace: each edit requires a non-empty 'path'")
    if edit.get("old") is not None and edit.get("new") is not None:
        old = Path(edit["old"]).read_bytes()
        new = Path(edit["new"]).read_bytes()
        label = str(edit["old"])
    elif "old_text" in edit and "new_text" in edit:
        old_val = "" if edit["old_text"] is None else str(edit["old_text"])
        new_val = "" if edit["new_text"] is None else str(edit["new_text"])
        old = old_val.encode("utf-8")
        new = new_val.encode("utf-8")
        label = "old_text"
    else:
        raise TextReplaceError(f"{raw_path}: provide either old/new or old_text/new_text")
    if not old:
        raise TextReplaceError(f"{raw_path}: the old text ({label}) is empty")
    validate = edit.get("validate")
    if validate is not None and (not isinstance(validate, str) or not validate.strip()):
        raise TextReplaceError(f"{raw_path}: validate must be a non-empty string")
    return raw_path, old, new, label, validate


def _indent_hint(text: bytes, old: bytes) -> str:
    try:
        text_str = text.decode("utf-8")
        old_str = old.decode("utf-8")
    except UnicodeDecodeError:
        return ""
    lines = old_str.splitlines(keepends=True)
    non_blank = [line for line in lines if line.strip()]
    if not non_blank:
        return ""
    min_indent = min(len(line) - len(line.lstrip(" ")) for line in non_blank)
    for delta in (-2, 2, -4, 4, -6, 6, -8, 8, -1, 1, -3, 3):
        if delta < 0 and -delta > min_indent:
            continue
        shifted = "".join(
            line
            if not line.strip()
            else (line[-delta:] if delta < 0 else (" " * delta) + line)
            for line in lines
        )
        if text_str.count(shifted) == 1:
            return (
                f" (hint: matches once if shifted by {delta:+d} spaces; "
                "check YAML '|2' indent or use old/new files)"
            )
    return ""


def _apply_bytes(
    raw_path: str, text: bytes, old: bytes, new: bytes, label: str
) -> tuple[bytes, bool]:
    done = new in text if new else old not in text
    if done:
        return text, False
    count = text.count(old)
    if count != 1:
        hint = _indent_hint(text, old) if count == 0 else ""
        raise TextReplaceError(
            f"{raw_path}: the old text ({label}) is there {count} times; "
            f"it must be there once{hint}"
        )
    return text.replace(old, new), True


def run_batch(
    edits: list[dict[str, Any]], mode: str = "apply", validate: str | None = None
) -> dict[str, int]:
    if mode not in ("check", "apply") or not isinstance(edits, list):
        raise TextReplaceError("text_replace: invalid batch mode or edits list")

    buffers: dict[Path, bytes] = {}
    raw_names: dict[Path, str] = {}
    validators: dict[Path, str] = {}
    dirty: set[Path] = set()
    changed_count = 0

    for edit in edits:
        raw_path, old, new, label, edit_val = _load_edit_bytes(edit)
        path = Path(raw_path).resolve()
        if path not in buffers:
            buffers[path] = path.read_bytes()
            raw_names[path] = raw_path
        if edit_val:
            validators[path] = edit_val
        elif validate and path not in validators:
            validators[path] = validate
        updated, did_change = _apply_bytes(raw_path, buffers[path], old, new, label)
        if did_change:
            buffers[path] = updated
            dirty.add(path)
            changed_count += 1

    for path in dirty:
        val = validators.get(path)
        if mode == "apply" or val:
            _write_atomic(
                path,
                buffers[path],
                validate=val,
                raw_path=raw_names[path],
                apply=(mode == "apply"),
            )

    return {"changed": changed_count}


def _run_single(
    raw_path: str,
    old: bytes,
    new: bytes,
    mode: str,
    label: str,
    validate: str | None = None,
) -> None:
    path = Path(raw_path).resolve()
    if not old:
        raise TextReplaceError(f"{raw_path}: the old text ({label}) is empty")
    updated, did_change = _apply_bytes(raw_path, path.read_bytes(), old, new, label)
    if did_change and (mode == "apply" or validate):
        _write_atomic(path, updated, validate=validate, raw_path=raw_path, apply=(mode == "apply"))
    sys.stdout.write("changed\n" if did_change else "ok\n")


def main() -> None:
    try:
        if len(sys.argv) == 2 and sys.argv[1] == "--batch":
            req = json.loads(sys.stdin.read())
            res = run_batch(
                req.get("edits"),
                mode=req.get("mode", "apply"),
                validate=req.get("validate"),
            )
            sys.stdout.write(json.dumps(res) + "\n")
        elif len(sys.argv) == 2 and sys.argv[1] == "--json":
            req = json.loads(sys.stdin.read())
            mode = req.get("mode", "apply")
            if mode not in ("check", "apply"):
                raise TextReplaceError("text_replace: invalid mode")
            raw_path, old, new, label, validate = _load_edit_bytes(req)
            _run_single(raw_path, old, new, mode, label, validate=validate)
        elif len(sys.argv) == 5 and sys.argv[4] in ("check", "apply"):
            _run_single(
                sys.argv[1],
                Path(sys.argv[2]).read_bytes(),
                Path(sys.argv[3]).read_bytes(),
                sys.argv[4],
                sys.argv[2],
            )
        else:
            sys.exit(__doc__)
    except TextReplaceError as exc:
        sys.exit(str(exc))


if __name__ == "__main__":
    main()
