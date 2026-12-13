"""In-process Ansible action plugin for text_replace (zero subprocess spawns)."""

from __future__ import annotations

import importlib.util
from pathlib import Path
from typing import Any

from ansible.plugins.action import ActionBase

_MOD: Any = None


def _load_module() -> Any:
    global _MOD
    if _MOD is not None:
        return _MOD
    path = Path(__file__).resolve().parent.parent / "roles" / "text_replace" / "files" / "text_replace.py"
    spec = importlib.util.spec_from_file_location("_ap_text_replace", path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {path}")
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    _MOD = mod
    return mod


class ActionModule(ActionBase):
    TRANSFERS_FILES = False

    def run(self, tmp: Any = None, task_vars: Any = None) -> dict[str, Any]:
        super().run(tmp, task_vars)
        args = self._task.args or {}
        edits = args.get("edits")
        validate = args.get("validate")
        mode = "check" if self._play_context.check_mode else "apply"
        try:
            mod = _load_module()
            res = mod.run_batch(edits, mode=mode, validate=validate)
        except Exception as exc:
            return {"failed": True, "msg": str(exc)}
        return {"changed": res["changed"] > 0, "changed_edits": res["changed"]}
