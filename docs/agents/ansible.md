# `ap`: act with Ansible tasks

`.agents/ap.py` runs Ansible tasks from stdin on `localhost`, in the
current folder. One call can find, edit, verify, and report. It is
idempotent: a second run reports `Changed 0`.

## Run

- `.agents/ap.py <<'YML'`: a bare task list (a full playbook also works).
  Quote the tag: `<<'YML'`. Relative paths start at `$PWD`. Another repo:
  `cd ../x && /path/.agents/ap.py`. No setup, no temp files, no prompts.
- Flags pass to `ansible-playbook`: `--check --diff` (preview), `-e k=v`,
  `--tags t`. `ap.py site.yml` runs a file.
- Preview, then apply, in one call (the apply does not wait for you):
  `t=$(cat <<'YML' ... YML); ap.py --check --diff <<<"$t" && ap.py <<<"$t"`.
- Find code by what it does with ripwire. Select files by name or text
  with `find` in the batch. Housekeeping stays in `just`.
- Help: `ansible-doc -s MODULE`; examples:
  `ansible-doc MODULE | sed -n '/^EXAMPLES/,$p'`.

<!-- BEGIN ap: habits -->
## Habits

- Every file change goes through `ap.py`, also a new file and a delete:
  `copy: {dest: p, content: |}`, `file: {path: p, state: absent}`. Not
  `Write`, `Edit`, `sed`, `rm`, or `python3 -` unless your report says
  why.
- New file: `copy` with `content`. Add `force: false` to write it only when it is missing.
- Make several files in one batch, then one `assert` that checks them.
- Literal text goes in files made with a quoted heredoc, then the
  `text_replace` role copies the bytes; see AGENTS.md. It is never a
  YAML, Jinja2, or regexp value, so it needs no escapes.
- Text with `{{` or `{%` (Jinja, Go templates, Helm, a justfile
  `{{ quote(x) }}`): write `content: !unsafe |`, or Ansible fills it
  in and fails. In a regexp: `'{% raw %}a{{2}}{% endraw %}'`.
- A batch whose text holds a line `YML`: use another tag, `<<'TASKS'`.
- Do not pipe a preview into `grep` or `tail` before `&&`: the pipe
  hides the exit status. Run `set -o pipefail` first.
- Quote a whole `that:` item when it holds `: `, as in
  `- "'a: b' in lookup('file', p)"`.
- A block whose first line starts with a tab or a space (Go code): `|2`.
  A plain `|` fails with "Tabs are usually invalid". Others: `|` clip,
  `|-` strip, `|+` keep, `>` fold.
- To add a line once, use `lineinfile`. A `replace` whose new text holds its own match adds it again.
- `lineinfile` `line` is one line. With `\n` in it, it never matches and is added on each run.
- An `assert` must pass on a second run too:
  `that: r.changed or 'x' in lookup('file', p)`; `r.changed` alone fails.
- One-off edits in docs: `replace` or `lineinfile`. `blockinfile` leaves
  its markers; use it for a block that you manage again later.
<!-- END ap: habits -->

## Small example

```bash
.agents/ap.py --check --diff <<'YML'
- lineinfile: {path: go.mod, regexp: '^go ', line: 'go 1.24'}
- replace: {path: README.md, regexp: '\bv0\.2\.0\b', replace: 'v0.3.0'}
YML
```

## Full example: find, edit, report, verify

```bash
.agents/ap.py --check --diff <<'YML'
- vars: {old: oldlib, new: newlib}
  block:
  - find: {paths: src, patterns: '*.py', recurse: true,
           contains: '\b{{ old }}\b', read_whole_file: true}
    register: found
  - replace: {path: '{{ item.path }}', regexp: '\b{{ old }}\b', replace: '{{ new }}'}
    loop: '{{ found.files }}'
    loop_control: {label: '{{ item.path }}'}
    register: edited
  - lineinfile: {path: requirements.txt, regexp: '^{{ old }}\b', line: '{{ new }}>=2.0'}
  - blockinfile:
      path: README.md
      marker: '<!-- {mark} ap: migration -->'
      insertafter: '^## Usage'
      block: |
        This project uses `{{ new }}`, not `{{ old }}`.
  - slurp: {src: package.json}
    register: p
  - copy:
      dest: package.json
      content: "{{ (p.content | b64decode | from_json)
        | combine({'scripts': {'lint': 'eslint .'}}, recursive=true)
        | to_nice_json(indent=2) }}\n"
      validate: 'python3 -m json.tool %s'
  - debug:
      msg: "{{ edited.results | selectattr('changed') | map(attribute='item.path') | list }}"
  - find: {paths: src, patterns: '*.py', recurse: true,
           contains: '\b{{ old }}\b', read_whole_file: true}
    register: left
  - assert:
      that: left.matched == 0 or ansible_check_mode
      fail_msg: "still uses {{ old }}: {{ left.files | map(attribute='path') | list }}"
      quiet: true
YML
```

## Output

```text
# t2                    one heading per task (tN and its name)
Changed 2, ok 0         counts; each loop item counts one
--- before: src/a.py    with --diff: the change
> warn: ...             a warning: often the task did nothing
> src/a.py              a debug value; a list prints one line each
> rc 1: ...             details on failures only
# done (check mode)     then the totals
```

Exit 0: passed (also when `rescue` caught a failure). 2: a task failed.
4: bad YAML or module name; the error shows the `<stdin>` line and
column. `Changed 0` where you expected more: nothing matched.

## Recipes

- `lineinfile`: `regexp` + `line` sets or adds a line; `search_string`
  for literal text; `state: absent` deletes; `insertafter`/`insertbefore`
  (regex, `BOF`, `EOF`; `firstmatch: true`); `backrefs: true` with
  `\g<1>` keeps parts of the line; `create: true`.
- `blockinfile`: `marker: '<!-- {mark} ap: NAME -->'` in the comment
  style of the file; `insertafter`/`insertbefore`; `prepend_newline`,
  `append_newline`; `state: absent` removes; a loop with
  `{{ item.name }}` in the marker makes one block per item;
  `block: "{{ lookup('file', f) | indent(width=6, first=true) }}"`.
- `replace`: every match; `^`/`$` per line; `after`/`before` limit the
  range; no `replace:` deletes; groups `\1`, `\g<name>`.
- Whole files: `copy` with `content`; `template`; `validate: 'cmd %s'`
  writes only if `cmd` passes (also on the three modules above).
- Structured: JSON or YAML with `slurp` + `from_json`/`from_yaml` +
  `combine` + `to_nice_json`/`to_nice_yaml` (YAML comments are lost);
  `community.general.ini_file` (`section`, `option`, `value`);
  `community.general.xml` (`xpath`, `value`, `namespaces`; `count: true`
  or `content: attribute` to read).
- Select: `find` (`patterns`, `use_regex`, `contains` +
  `read_whole_file: true`, `hidden`, `depth`, `file_type`, `limit`);
  skip a folder with `rejectattr('path', 'search', '(^|/)vendor/')`;
  `stat` (`s.stat.exists`).
- Read: `lookup('file', p)`, `lookup('pipe', cmd)`, `regex_findall`.
- Run: `command` (`argv` list, `stdin`, `chdir`, `creates`, `removes`);
  `shell` for pipes, with `{{ v | quote }}`; `changed_when: false` for a
  read; `failed_when: false` then read `.rc`; `until`/`retries`/`delay`.
- Net: `uri` (`status_code`, `return_content`, `.json`, wait with
  `until`); `get_url` (`checksum: 'sha256:URL'`); `unarchive` (URL or
  file, `remote_src: true`, `creates`, `dest: '{{ playbook_dir }}/d'`);
  `community.general.archive`; `git` (`version`).
- Files: `file` (`state: directory|absent|link|touch`;
  `modification_time: preserve` keeps `touch` idempotent).
- Flow: `block` + `vars` + `rescue`; `loop` + `loop_control.label`;
  `register` (`r.results` in a loop); `include_tasks`; `tags`.

## Traps

- `replace` output that matches its regexp changes again on each run:
  anchor it with `\b`: `'\bpool\b'` does not match `pooling` or `repool`.
- `contains` without `read_whole_file: true` matches only at line start.
- A marker without `{mark}` breaks the file. The default `#` marker is
  wrong in Markdown and Go.
- `lineinfile` with a `regexp` and no match appends the line.
- `\1` before a digit: write `\g<1>8080`. One backslash in
  `replace:` text is `\\`, as in `'\\bpool'`; `\s` alone fails.
- `(?m)` goes only in `after` of `replace`, not in `before`.
- `find` `excludes` matches names, not folders.
- In `--check`: `command`, `shell`, and `uri` are skipped (add
  `check_mode: false` to reads); a task fails if it needs a file or
  folder that an earlier task makes; `lookup('file')` sees the old file
  (guard with `or ansible_check_mode`).
- No module makes its target folder: `file: {state: directory}` first.
- `git` with `depth: 1` and a tag fails on rerun: add `update: false`.
- YAML: quote `{{ … }}` values and values with `: `; regexps in single
  quotes, `''` is one quote (`'it''s\s+\bpool\b'`);
  `register: on|yes|no` is a boolean; `!unsafe` writes
  `{{ … }}` text as it is.
- `failed_when` gives an unclear message: `register`, then `assert` with
  `fail_msg`.
- Never `become`, `pause`, `--step`: `ap` cannot answer prompts.
- A batch that fails halfway keeps its done tasks. Fix it and rerun, or
  `git checkout -- FILE`.

<!-- BEGIN ap: roles -->
## Roles

Roles in `.agents/roles` do jobs that a few modules cannot do safely. Use one with `include_role` (see the example in AGENTS.md). `just roles` prints this list; `just roles-doc` writes it here.

- `go_move`: Move one Go function or method to another Go file. Vars: `go_dest`, `go_func`, `go_src`.
- `text_replace`: Replace text with text from files, byte for byte; no escapes, no regexp. Vars: `edits`.
<!-- END ap: roles -->

## Tool

`.agents/ap.py` (stdin, cwd, config, Python), `.agents/ansible.cfg`,
`.agents/ansible_callback_plugins/agent_md.py` (output). `ap.py` patches
`Playbook.load` and `DataLoader`. After an Ansible upgrade, test a
relative path: a wrong folder shows as "does not exist".
