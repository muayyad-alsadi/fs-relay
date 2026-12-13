#! /usr/bin/env python3

"""ap: run Ansible tasks from stdin against the current directory.

Usage:

    .agents/ap.py <<'YML'                 # a bare task list: no play header
    - find: {paths: src, patterns: '*.go'}
      register: f
    YML
    .agents/ap.py --check --diff <<'YML'  # ansible-playbook flags pass on
    .agents/ap.py site.yml                # a playbook file runs as usual

Why: for a local connection, Ansible runs each module in the folder of
the playbook file. A playbook on stdin is /dev/stdin, so modules ran in
/dev. Here the stdin playbook gets a virtual path, $PWD/<stdin>. Nothing is
written to disk. Relative paths in tasks, `src:` of copy and template,
and lookups resolve from $PWD.

No setup: ap.py finds ansible.cfg next to itself, and it restarts with the
Python of ansible-playbook if this Python cannot import Ansible.

Speed: ap_hack.py makes a run start about 0.5 s faster; see its notes.
"""

import io
import os
import pathlib
import shlex
import shutil
import signal
import sys
import types

HERE = os.path.dirname(os.path.realpath(__file__))


def bootstrap():
    """Set the config, and get a Python that can import Ansible."""
    # Ansible reads its config when it is imported: set it first
    os.environ['ANSIBLE_CONFIG'] = os.path.join(HERE, 'ansible.cfg')
    try:
        import ansible  # noqa: F401
        return
    except ImportError:
        pass
    # a pipx or venv install: use the interpreter of ansible-playbook
    exe = shutil.which('ansible-playbook')
    if not exe or os.environ.get('AP_REEXEC'):
        sys.exit('ap: cannot import ansible; install ansible-core')
    with open(exe, 'rb') as f:
        first = f.readline().decode(errors='replace')
    if not first.startswith('#!'):
        sys.exit(f'ap: cannot find the Python of {exe}')
    cmd = shlex.split(first[2:].strip())
    os.environ['AP_REEXEC'] = '1'  # stop a loop if that Python fails too
    os.execvp(cmd[0], cmd + [os.path.realpath(__file__)] + sys.argv[1:])


bootstrap()

# after bootstrap(): ap_hack imports Ansible, with its patches in place
if HERE not in sys.path:
    sys.path.insert(0, HERE)  # `python -P` does not add the script folder
from ap_hack import (  # noqa: E402
    DataLoader, Playbook, PlaybookCLI, _error_utils, fast_exit)

STDIN = '/dev/stdin'
VIRTUAL = os.path.join(os.getcwd(), '<stdin>')  # never created
PLAY_KEYS = {'hosts', 'import_playbook', 'ansible.builtin.import_playbook'}


def as_playbook(data):
    """Wrap a bare task list in a localhost play; keep a playbook as is.

    The wrap is done on parsed data, not on text, so error line numbers
    match the lines of the input.
    """
    if isinstance(data, list) and data and not any(
            isinstance(x, dict) and PLAY_KEYS & x.keys() for x in data):
        return [{'hosts': 'localhost', 'gather_facts': False, 'tasks': data}]
    return data


class _Path(pathlib.Path):
    """Error messages read source lines from the file; serve stdin text."""

    def open(self, *args, **kwargs):
        if str(self) == VIRTUAL:
            return io.StringIO(_SOURCE)
        return super().open(*args, **kwargs)


_SOURCE = ''


def patch(source):
    global _SOURCE
    _SOURCE = source
    data = source.encode()

    orig_load = Playbook.load

    def load(file_name, variable_manager=None, loader=None):
        if file_name == STDIN:
            file_name = VIRTUAL  # its dirname becomes the loader basedir
        return orig_load(file_name, variable_manager, loader)

    orig_get = DataLoader._get_file_contents

    def get(self, file_name):
        if file_name == VIRTUAL:
            return data, True
        return orig_get(self, file_name)

    orig_from_file = DataLoader.load_from_file

    def from_file(self, file_name, *args, **kwargs):
        ds = orig_from_file(self, file_name, *args, **kwargs)
        if self.path_dwim(file_name) == VIRTUAL:
            ds = as_playbook(ds)
        return ds

    Playbook.load = staticmethod(load)
    DataLoader._get_file_contents = get
    DataLoader.load_from_file = from_file
    _error_utils.pathlib = types.SimpleNamespace(Path=_Path)


def has_playbook_arg(args):
    """Return True when args includes a positional playbook path."""
    cli = PlaybookCLI(['ap'] + args)
    cli.init_parser()
    for a in cli.parser._actions:
        if a.dest == 'args':
            a.nargs = '*'
    try:
        opts, _ = cli.parser.parse_known_args(args)
    except SystemExit:
        return False
    return bool(getattr(opts, 'args', None))


def main(argv):
    # `ap ... | head` must end quietly, not with a traceback
    signal.signal(signal.SIGPIPE, signal.SIG_DFL)
    args = list(argv)
    if any(a in ('-h', '--help', '--version') for a in args):
        PlaybookCLI.cli_executor(['ap'] + args)
        return
    use_stdin = not has_playbook_arg(args)
    if use_stdin:
        if sys.stdin.isatty():
            sys.exit('ap: give tasks on stdin, or a playbook file')
        source = sys.stdin.read()
        if not source.strip():
            sys.exit('ap: no tasks on stdin')
        patch(source)
        args.append(STDIN)  # passes the CLI file check; never read
    PlaybookCLI.cli_executor(['ap', '-i', 'localhost,', '-c', 'local'] + args)


if __name__ == '__main__':
    fast_exit(main, sys.argv[1:])
