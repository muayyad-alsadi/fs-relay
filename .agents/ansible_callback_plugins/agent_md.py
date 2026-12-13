# .agents/callback_plugins/agent_md.py
# Markdown stdout callback for AI agents, tuned for minimal tokens.
#
#   # t1                      <- every task gets tN; its name is appended if given
#   Changed 2, ok 1           <- counts per task (loop items / hosts)
#   # t2 install deps
#   Changed 0, ok 0, failed 1
#   > rc 1: non-zero return code     <- details only on errors
#   > npm ERR! missing script: lint
#   > warn: Skipped 'src' path ...  <- warnings, always (a no-op looks like ok)
#   --- before: a.py               <- with --diff: unified diff of changes
#   # done
#   Changed 2, ok 1, failed 1

import json

from ansible import context
from ansible.plugins.callback import CallbackBase

DOCUMENTATION = '''
name: agent_md
type: stdout
short_description: Compact markdown output for AI agents
description:
  - One heading per task (tN plus its name if set), one count line, details only on errors.
'''

TAIL_LINES = 15    # last N lines of stderr/stdout kept per error
MAX_CHARS = 1500   # hard cap on output kept per error
LABEL_CHARS = 60   # cap on loop item labels
DIFF_LINES = 200   # cap on diff lines kept per task

KEYS = ('changed', 'ok', 'failed', 'ignored', 'skipped')


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = 'stdout'
    CALLBACK_NAME = 'agent_md'

    def __init__(self):
        super().__init__()
        self._n = 0
        self._cur = None
        self._errs = []
        self._tot = dict.fromkeys(KEYS, 0)

    # ---------- output ----------

    def _out(self, s):
        self._display.display(s)

    @staticmethod
    def _line(c):
        parts = [f"Changed {c['changed']}", f"ok {c['ok']}"]
        parts += [f'{k} {c[k]}' for k in ('failed', 'ignored', 'skipped') if c[k]]
        return ', '.join(parts)

    def _flush(self):
        if self._cur is None:
            return
        self._out(self._line(self._cur))
        for line in self._errs:
            self._out(line)
        for k in KEYS:
            self._tot[k] += self._cur[k]
        self._cur, self._errs = None, []

    # ---------- task boundaries ----------

    def _start(self, task):
        self._flush()
        self._n += 1
        name = (task.name or '').strip()   # empty when the task has no name:
        self._out(f'# t{self._n}' + (f' {name}' if name else ''))
        self._cur = dict.fromkeys(KEYS, 0)

    def v2_playbook_on_task_start(self, task, is_conditional):
        self._start(task)

    def v2_playbook_on_handler_task_start(self, task):
        self._start(task)

    # ---------- results ----------

    def _label(self, res):
        s = str(self._get_item_label(res))
        return s if len(s) <= LABEL_CHARS else s[:LABEL_CHARS - 3] + '...'

    @staticmethod
    def _host(r):
        h = r._host.get_name()
        return '' if h in ('localhost', '127.0.0.1') else h

    @staticmethod
    def _tail(text):
        lines = str(text).rstrip().splitlines()[-TAIL_LINES:]
        return '\n'.join(lines)[-MAX_CHARS:]

    def _err(self, res, kind, host, item=None):
        self._cur[kind] += 1
        head = []
        if item is not None:
            head.append(f'[{item}]')
        if host:
            head.append(f'@{host}')
        if kind == 'ignored':
            head.append('(ignored)')
        rc = res.get('rc')
        if rc not in (None, 0):
            head.append(f'rc {rc}:')
        msg = str(res.get('msg') or '').strip()
        first, _, rest = msg.partition('\n')
        head.append(first[:200] or 'failed')
        self._errs.append('> ' + ' '.join(head))
        body = [rest] if rest else []
        for k in ('stderr', 'module_stderr', 'exception', 'stdout', 'module_stdout'):
            v = str(res.get(k) or '').strip()
            if v and v != '(traceback unavailable)':   # first real source only
                body.append(v)
                break
        for chunk in body:
            for line in self._tail(chunk).splitlines():
                self._errs.append(f'> {line}')

    @staticmethod
    def _loop_items(res):
        items = res.get('results')
        if isinstance(items, list) and items and all(
                isinstance(x, dict) and ('ansible_loop_var' in x or 'item' in x) for x in items):
            return items
        return None   # e.g. dnf/apt return a non-loop 'results' list

    def _count(self, r, failed=False, ignore=False, unreachable=False,
               skipped=False):
        if self._cur is None:
            self._cur = dict.fromkeys(KEYS, 0)
        res, host = r._result, self._host(r)
        kind = 'ignored' if ignore else 'failed'

        if unreachable:
            res = dict(res, msg='unreachable: ' + str(res.get('msg') or ''))
            self._err(res, 'failed', host)
            return

        self._warn(res)
        items = self._loop_items(res)
        if items is not None:
            item_failed = False
            for x in items:
                self._warn(x, self._label(x))
                if x.get('failed'):
                    item_failed = True
                    self._err(x, kind, host, self._label(x))
                elif x.get('skipped') or 'skip_reason' in x:
                    self._cur['skipped'] += 1
                elif x.get('changed'):
                    self._cur['changed'] += 1
                else:
                    self._cur['ok'] += 1
            if failed and not item_failed:
                self._err(res, kind, host)
            return

        if failed:
            self._err(res, kind, host)
        elif skipped or res.get('skipped'):
            self._cur['skipped'] += 1
        elif res.get('changed'):
            self._cur['changed'] += 1
        else:
            self._cur['ok'] += 1

    def _warn(self, res, item=None):
        # a no-op with a warning looks like success: always show it
        tag = f' [{item}]' if item is not None else ''
        msgs = [str(w) for w in res.get('warnings') or []]
        for m in msgs:
            self._errs.append(f'> warn{tag}: ' + m.strip().splitlines()[0][:200])

    def v2_on_file_diff(self, r):
        res = r._result
        items = self._loop_items(res) or [res]
        lines = []
        for x in items:
            if x.get('changed') and x.get('diff'):
                lines += self._get_diff(x['diff']).rstrip().splitlines()
        if len(lines) > DIFF_LINES:
            cut = len(lines) - DIFF_LINES
            lines = lines[:DIFF_LINES] + [f'... {cut} more diff lines']
        self._errs.extend(lines)

    @staticmethod
    def _debug_lines(text):
        lines = str(text).rstrip().splitlines()
        cut_lines = max(0, len(lines) - TAIL_LINES)
        if cut_lines:
            lines = lines[:TAIL_LINES]
        joined = '\n'.join(lines)
        cut_chars = max(0, len(joined) - MAX_CHARS)
        if cut_chars:
            joined = joined[:MAX_CHARS]
        out = joined.splitlines() if joined else []
        if cut_lines or cut_chars:
            parts = []
            if cut_lines:
                parts.append(f'{cut_lines} more lines')
            if cut_chars:
                parts.append(f'{cut_chars} more chars')
            out.append('... (' + ', '.join(parts) + ' omitted)')
        return out

    def _debug(self, r):
        # debug is how a task list reports a value: print msg or var
        if r._task.action not in ('debug', 'ansible.builtin.debug'):
            return
        for x in self._loop_items(r._result) or [r._result]:
            v = x.get('msg', {k: x[k] for k in x if not k.startswith(
                ('_ansible', 'ansible_', 'changed', 'failed', 'item'))})
            if isinstance(v, list) and all(isinstance(i, str) for i in v):
                v = '\n'.join(v)   # a list of strings: one line each
            elif not isinstance(v, str):
                v = json.dumps(v, default=str)
            self._errs.extend('> ' + ln for ln in self._debug_lines(v))

    def v2_runner_on_ok(self, r):
        self._count(r)
        self._debug(r)

    def v2_runner_on_skipped(self, r):
        # Ansible strips 'skipped' from the result before this call
        self._count(r, skipped=True)

    def v2_runner_on_failed(self, r, ignore_errors=False):
        self._count(r, failed=True, ignore=ignore_errors)

    def v2_runner_on_unreachable(self, r):
        self._count(r, unreachable=True)

    def v2_playbook_on_no_hosts_matched(self):
        self._out('> no hosts matched')

    # ---------- end ----------

    def v2_playbook_on_stats(self, stats):
        self._flush()
        check = ' (check mode)' if context.CLIARGS.get('check') else ''
        self._out(f'# done{check}')
        self._out(self._line(self._tot))
