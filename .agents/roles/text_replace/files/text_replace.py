#!/usr/bin/env python3
"""text_replace: replace exact literal bytes in files, once, idempotently.

Supports:
  text_replace.py --batch  (reads {"mode": ..., "edits": [...]} JSON on stdin)
  text_replace.py --json   (reads one edit JSON object on stdin)
  text_replace.py PATH OLD_FILE NEW_FILE check|apply
"""

from __future__ import annotations

import json
import os
import shutil
import sys
import tempfile
from pathlib import Path
from typing import Any


def _write_atomic(path: Path, data: bytes) -> None:
    """Write data atomically to path while preserving symlinks and permissions."""
    target = path.resolve()
    fd, tmp_name = tempfile.mkstemp(dir=target.parent)
    tmp_path = Path(tmp_name)
    replaced = False
    try:
        with os.fdopen(fd, "wb") as handle:
            handle.write(data)
        shutil.copymode(target, tmp_path)
        tmp_path.replace(target)
        replaced = True
    finally:
        if not replaced and tmp_path.exists():
            tmp_path.unlink()


def _load_edit_bytes(edit: dict[str, Any]) -> tuple[str, bytes, bytes, str]:
    raw_path = edit.get("path")
    if not isinstance(raw_path, str) or not raw_path:
        sys.exit("text_replace: each edit requires a non-empty 'path'")
    if edit.get("old") is not None and edit.get("new") is not None:
        old = Path(edit["old"]).read_bytes()
        new = Path(edit["new"]).read_bytes()
        label = str(edit["old"])
    elif edit.get("old_text") is not None and edit.get("new_text") is not None:
        old = str(edit["old_text"]).encode("utf-8")
        new = str(edit["new_text"]).encode("utf-8")
        label = "old_text"
    else:
        sys.exit(f"{raw_path}: provide either old/new or old_text/new_text")
    if not old:
        sys.exit(f"{raw_path}: the old text ({label}) is empty")
    return raw_path, old, new, label


def _apply_bytes(
    raw_path: str, text: bytes, old: bytes, new: bytes, label: str
) -> tuple[bytes, bool]:
    done = new in text if new else old not in text
    if done:
        return text, False
    count = text.count(old)
    if count != 1:
        sys.exit(
            f"{raw_path}: the old text ({label}) is there {count} times; "
            "it must be there once"
        )
    return text.replace(old, new), True


def _run_batch(req: dict[str, Any]) -> None:
    mode = req.get("mode", "apply")
    edits = req.get("edits")
    if mode not in ("check", "apply") or not isinstance(edits, list):
        sys.exit("text_replace: invalid batch mode or edits list")

    buffers: dict[Path, bytes] = {}
    dirty: set[Path] = set()
    changed_count = 0

    for edit in edits:
        raw_path, old, new, label = _load_edit_bytes(edit)
        path = Path(raw_path).resolve()
        if path not in buffers:
            buffers[path] = path.read_bytes()
        updated, did_change = _apply_bytes(raw_path, buffers[path], old, new, label)
        if did_change:
            buffers[path] = updated
            dirty.add(path)
            changed_count += 1

    if mode == "apply":
        for path in dirty:
            _write_atomic(path, buffers[path])

    sys.stdout.write(json.dumps({"changed": changed_count}) + "\n")


def _run_single(raw_path: str, old: bytes, new: bytes, mode: str, label: str) -> None:
    path = Path(raw_path).resolve()
    if not old:
        sys.exit(f"{raw_path}: the old text ({label}) is empty")
    updated, did_change = _apply_bytes(raw_path, path.read_bytes(), old, new, label)
    if did_change and mode == "apply":
        _write_atomic(path, updated)
    sys.stdout.write("changed\n" if did_change else "ok\n")


if __name__ == "__main__":
    if len(sys.argv) == 2 and sys.argv[1] == "--batch":
        _run_batch(json.loads(sys.stdin.read()))
    elif len(sys.argv) == 2 and sys.argv[1] == "--json":
        req = json.loads(sys.stdin.read())
        mode = req.get("mode", "apply")
        if mode not in ("check", "apply"):
            sys.exit("text_replace: invalid mode")
        raw_path, old, new, label = _load_edit_bytes(req)
        _run_single(raw_path, old, new, mode, label)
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
