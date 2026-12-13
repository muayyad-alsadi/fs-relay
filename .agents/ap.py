#! /usr/bin/env python3

"""ap: run Ansible tasks from stdin against the current directory.

Usage:

    .agents/ap.py <<'YML'                         # bare task list on stdin
    - find: {paths: internal, patterns: '*.go'}
      register: f
    YML
    .agents/ap.py --verify --cleanup "$d" -e "d=$d" <<'YML'
    .agents/ap.py --check --diff <<'YML'          # ansible-playbook flags pass on
    .agents/ap.py site.yml                        # a playbook file runs as usual

Flags handled by ap.py:
    --verify         Run apply, then rerun in --check mode in the same process
                     and fail if --check still reports changes.
    --cleanup DIR    Remove DIR in a finally block after the run.
"""

from __future__ import annotations

import io
import os
import pathlib
import shlex
import shutil
import signal
import sys
import types
from pathlib import Path

HERE = Path(__file__).resolve().parent


def bootstrap() -> None:
    """Set the config, and get a Python that can import Ansible."""
    os.environ["ANSIBLE_CONFIG"] = str(HERE / "ansible.cfg")
    try:
        import ansible  # noqa: F401
    except ImportError:
        pass
    else:
        return
    exe = shutil.which("ansible-playbook")
    if not exe or os.environ.get("AP_REEXEC"):
        sys.exit("ap: cannot import ansible; install ansible-core")
    with Path(exe).open("rb") as handle:
        first = handle.readline().decode(errors="replace")
    if not first.startswith("#!"):
        sys.exit(f"ap: cannot find the Python of {exe}")
    cmd = shlex.split(first[2:].strip())
    os.environ["AP_REEXEC"] = "1"
    os.execvp(cmd[0], [*cmd, str(Path(__file__).resolve()), *sys.argv[1:]])  # noqa: S606


bootstrap()

if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))
from ap_hack import (  # noqa: E402
    DataLoader,
    Playbook,
    PlaybookCLI,
    _error_utils,
    fast_exit,
)

STDIN = "/dev/stdin"
VIRTUAL = str(Path.cwd() / "<stdin>")
PLAY_KEYS = {"hosts", "import_playbook", "ansible.builtin.import_playbook"}
_STATE = {"source": ""}


_VERIFY_SKIP_ASSERT = frozenset({"assert", "ansible.builtin.assert"})
_VERIFY_SKIP_CMD = frozenset(
    {"command", "ansible.builtin.command", "shell", "ansible.builtin.shell"}
)
def _guard_task_for_verify(task: dict[object, object]) -> None:
    """Disable assert and read-only command/shell tasks during --verify pass 2."""
    for key in ("block", "rescue", "always"):
        nested = task.get(key)
        if isinstance(nested, list):
            _guard_task_list_for_verify(nested)
    is_assert = any(key in task for key in _VERIFY_SKIP_ASSERT)
    is_readonly_cmd = (
        any(key in task for key in _VERIFY_SKIP_CMD)
        and task.get("changed_when") is False
        and not task.get("register")
    )
    if is_assert or is_readonly_cmd:
        task["when"] = False


def _guard_task_list_for_verify(tasks: list[object]) -> None:
    for item in tasks:
        if isinstance(item, dict):
            _guard_task_for_verify(item)


def _skip_verify_tasks(ds: object) -> object:
    """In the --verify second pass, skip assert and read-only command/shell tasks."""
    if not isinstance(ds, list):
        return ds
    for item in ds:
        if not isinstance(item, dict):
            continue
        for key in ("tasks", "pre_tasks", "post_tasks", "handlers"):
            nested = item.get(key)
            if isinstance(nested, list):
                _guard_task_list_for_verify(nested)
        _guard_task_for_verify(item)
    return ds


def as_playbook(data: object) -> object:
    """Wrap a bare task list in a localhost play; keep a playbook as is."""
    if (
        isinstance(data, list)
        and data
        and not any(isinstance(x, dict) and PLAY_KEYS & x.keys() for x in data)
    ):
        return [{"hosts": "localhost", "gather_facts": False, "tasks": data}]
    return data


class _Path(pathlib.Path):
    """Error messages read source lines from the file; serve stdin text."""

    def open(self, *args: object, **kwargs: object) -> object:  # noqa: A003
        if str(self) == VIRTUAL:
            return io.StringIO(_STATE["source"])
        return super().open(*args, **kwargs)  # type: ignore[arg-type]


def patch(source: str) -> None:
    _STATE["source"] = source
    data = source.encode()

    orig_load = Playbook.load

    def load(file_name: str, variable_manager: object = None, loader: object = None) -> object:
        if file_name == STDIN:
            file_name = VIRTUAL
        return orig_load(file_name, variable_manager, loader)

    orig_get = DataLoader._get_file_contents

    def get(self: object, file_name: str) -> tuple[bytes, bool]:
        if file_name == VIRTUAL:
            return data, True
        return orig_get(self, file_name)

    orig_from_file = DataLoader.load_from_file

    def from_file(self: object, file_name: str, *args: object, **kwargs: object) -> object:
        ds = orig_from_file(self, file_name, *args, **kwargs)
        if self.path_dwim(file_name) == VIRTUAL:  # type: ignore[attr-defined]
            ds = as_playbook(ds)
        if os.environ.get("AP_FAIL_ON_CHANGE") == "1":
            ds = _skip_verify_tasks(ds)
        return ds

    Playbook.load = staticmethod(load)
    DataLoader._get_file_contents = get
    DataLoader.load_from_file = from_file
    _error_utils.pathlib = types.SimpleNamespace(Path=_Path)


def _patch_verify_loader() -> None:
    """Ensure playbook files also skip assert/read-only commands on --verify pass 2."""
    orig_from_file = DataLoader.load_from_file

    def from_file(self: object, file_name: str, *args: object, **kwargs: object) -> object:
        ds = orig_from_file(self, file_name, *args, **kwargs)
        if os.environ.get("AP_FAIL_ON_CHANGE") == "1":
            ds = _skip_verify_tasks(ds)
        return ds

    DataLoader.load_from_file = from_file


def _split_ap_flags(argv: list[str]) -> tuple[bool, list[str], list[str]]:
    """Extract ap-only flags (--verify, --cleanup DIR) from argv."""
    verify = False
    cleanups: list[str] = []
    rest: list[str] = []
    idx = 0
    while idx < len(argv):
        arg = argv[idx]
        if arg == "--verify":
            verify = True
            idx += 1
        elif arg == "--cleanup" and idx + 1 < len(argv):
            cleanups.append(argv[idx + 1])
            idx += 2
        elif arg.startswith("--cleanup="):
            cleanups.append(arg.split("=", 1)[1])
            idx += 1
        else:
            rest.append(arg)
            idx += 1
    return verify, cleanups, rest


def _run_cli(args: list[str], *, fork: bool = False) -> int:
    """Invoke PlaybookCLI.cli_executor and return its integer exit code."""
    if fork:
        sys.stdout.flush()
        sys.stderr.flush()
        pid = os.fork()
        if pid == 0:
            rc = _run_cli(args, fork=False)
            sys.stdout.flush()
            sys.stderr.flush()
            os._exit(rc)
        _, status = os.waitpid(pid, 0)
        return os.waitstatus_to_exitcode(status)
    try:
        PlaybookCLI.cli_executor(["ap", "-i", "localhost,", "-c", "local", *args])
    except SystemExit as exc:
        return exc.code if isinstance(exc.code, int) else 1
    return 0


def _has_playbook_arg(args: list[str]) -> bool:
    """Return True when args includes a positional playbook path."""
    cli = PlaybookCLI(["ap", *args])
    cli.init_parser()
    for action in cli.parser._actions:
        if action.dest == "args":
            action.nargs = "*"
    try:
        opts, _ = cli.parser.parse_known_args(args)
    except SystemExit:
        return False
    return bool(getattr(opts, "args", None))


def main(argv: list[str]) -> None:
    signal.signal(signal.SIGPIPE, signal.SIG_DFL)
    verify, cleanups, args = _split_ap_flags(list(argv))
    try:
        if any(a in ("-h", "--help", "--version") for a in args):
            rc = _run_cli(args, fork=False)
            if rc != 0:
                raise SystemExit(rc)
            return
        use_stdin = not _has_playbook_arg(args)
        if use_stdin:
            if sys.stdin.isatty():
                sys.exit("ap: give tasks on stdin, or a playbook file")
            source = sys.stdin.read()
            if not source.strip():
                sys.exit("ap: no tasks on stdin")
            patch(source)
            args.append(STDIN)
        do_verify = verify and "--check" not in args and "-C" not in args
        rc = _run_cli(args, fork=do_verify)
        if rc != 0:
            raise SystemExit(rc)
        if do_verify:
            if not use_stdin:
                _patch_verify_loader()
            os.environ["AP_FAIL_ON_CHANGE"] = "1"
            try:
                rc2 = _run_cli(["--check", *args], fork=True)
            finally:
                os.environ.pop("AP_FAIL_ON_CHANGE", None)
            if rc2 != 0:
                raise SystemExit(rc2)
    finally:
        for path in cleanups:
            shutil.rmtree(path, ignore_errors=True)


if __name__ == "__main__":
    fast_exit(main, sys.argv[1:])
