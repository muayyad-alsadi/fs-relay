# `ap`: act with Ansible tasks

Make every change with `.agents/ap.py`. Keep literal text out of the
batch: put it in files, and let a role copy the bytes. Prove each batch
with an `assert` and with a `--check` rerun that reports `Changed 0`.
When a job repeats, or needs care, propose a role for it.

[AGENTS.md](../../AGENTS.md) holds the rules. This file gives the
details, in that order: run a batch, put literal text in files, prove
the result, reuse with roles. Module recipes and traps come last.

## Run a batch

- `.agents/ap.py <<'YML'` runs a bare task list from stdin on
  `localhost`, in the current folder. A full playbook also works.
  Relative paths start at `$PWD`. Another repo:
  `cd ../x && /path/.agents/ap.py`. It asks no questions.
- Quote the tag: `<<'YML'`. With an unquoted tag, the shell changes `$`
  and backticks in the batch.
- Flags go to `ansible-playbook`: `--check --diff` (preview), `-e k=v`,
  `--tags t`. `ap.py site.yml` runs a playbook file.
- Put many tasks in one batch: one round trip. Find code with ripwire;
  select files in the batch with `find`. Housekeeping stays in `just`.
- Every file change goes through `ap.py`: a new file, an edit, and a
  delete. A delete is `file: {path: P, state: absent}`, never `rm -rf`:
  the agent's safety check can block `rm -rf`. If you change a file in
  another way, say why in your report.
- Help: `ansible-doc -s MODULE`; examples:
  `ansible-doc MODULE | sed -n '/^EXAMPLES/,$p'`.

The output:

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

## Put literal text in files

Inline text passes through YAML, Jinja2, and a regexp, and each of
them can change it. Text in a file passes through none of them, so it
needs no escapes. Literal text is code, or any text with `\`, `{{`,
`{%`, `{#`, `$`, a backtick, a tab, or a quote.

| Need | How |
|---|---|
| the new text | `cat > "$d/1.new" <<'AP_TEXT_END'` |
| the old text | `sed -n '12,20p' FILE > "$d/1.old"`: cut it |
| no final newline, CRLF | `printf '%s' 'text' > "$d/1.new"` |
| a delete | `: > "$d/1.new"` |
| a change | the `text_replace` role |
| a new file | `copy: {src: '{{ d }}/f', dest: PATH}` |

- Make the folder with `d=$(mktemp -d)`, and pass it with
  `ap.py -e "d=$d"`. After the last run, remove it with `ap.py`:
  `.agents/ap.py -e "d=$d" <<<'- file: {path: "{{ d }}", state: absent}'`.
- The heredoc tag MUST NOT be a line of the text: not `EOF`, not
  `YML`. Use `AP_TEXT_END2` when the text shows this rule.
- Cut the old text from the file. Do not type it again: one wrong
  space and `text_replace` finds it 0 times.
- Your tool call turns `\uXXXX` into its character. Write that text
  with `printf '\134u00e9'`.
- Inline values are allowed only for short text without those
  characters: a regexp pattern, a key, a version number.

```bash
d=$(mktemp -d)
sed -n '/^func openReadOnly(/,/^}/p' example/open.go > "$d/1.old"
cat > "$d/1.new" <<'AP_TEXT_END'
func openReadOnly(p string) (*os.File, error) {
	return os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
AP_TEXT_END
t=$(cat <<'YML'
- include_role: {name: text_replace}
  vars:
    edits:
      - {path: example/open.go, old: '{{ d }}/1.old', new: '{{ d }}/1.new'}
- assert:
    that: "lookup('file', d ~ '/1.new') in lookup('file', 'example/open.go')"
    fail_msg: the new openReadOnly() is not in example/open.go
  when: not ansible_check_mode
YML
)
.agents/ap.py -e "d=$d" <<<"$t" && .agents/ap.py -e "d=$d" --check <<<"$t" | tail -1
.agents/ap.py -e "d=$d" <<<'- file: {path: "{{ d }}", state: absent}'
```

## Prove the result

- End the batch with an `assert`: a list of `that` and a `fail_msg`.
  Check the joint between the new text and the old text after it, not
  only the new text:
  `"lookup('file', d ~ '/1.new') ~ '\nnext old line' in lookup('file', P)"`.
- Skip the assert in `--check`, with `when: not ansible_check_mode`:
  the files have not changed yet.
- An `assert` must pass on a second run too. `r.changed` alone fails;
  write `r.changed or 'x' in lookup('file', p)`.
- Rerun the batch with `--check` in the same call. It MUST report
  `Changed 0`; a task that still changes would edit again on each run:
  `ap.py <<<"$t" && ap.py --check <<<"$t" | tail -1`.
- Validate when you can. The edit modules write the file only if the
  command passes: `validate: 'python3 -m json.tool %s'`,
  `'gofmt -e %s'`, `'xmllint --noout %s'`.
- Do not pipe into `grep` or `tail` before `&&`: the pipe hides the
  exit status. Run `set -o pipefail` first.
- A batch that fails halfway keeps its done tasks. Fix the batch and
  run it again: the done tasks report `ok`.

<!-- BEGIN ap: roles -->
## Reuse with roles

A role does a job that a few inline tasks cannot do safely. Use one with `include_role` and its vars (see the example in AGENTS.md). `just roles` prints this list; `just roles-doc` writes it here.

Propose a new role when a job repeats, or when it needs care, as `go_move` does for a Go function. Put it in `.agents/roles/NAME/`: `meta/argument_specs.yml` (a `short_description` and the vars, so `just roles` lists it), `tasks/main.yml`, a helper in `files/`, and `tests/test.yml` (run by `just test-agents`). Ask the user before you add it. When the user agrees, add it, run `just test-agents`, and then run `just roles-doc`.

- `go_move`: Move one Go function or method to another Go file. Vars: `go_dest`, `go_func`, `go_src`.
- `text_replace`: Replace text with text from files, byte for byte; no escapes, no regexp. Vars: `edits`.
<!-- END ap: roles -->

## Recipes

These are for inline values: patterns, keys, and versions.

- `lineinfile`: `regexp` + `line` sets or adds a line; `search_string`
  for literal text; `state: absent` deletes; `insertafter`/`insertbefore`
  (regex, `BOF`, `EOF`; `firstmatch: true`); `backrefs: true` with
  `\g<1>` keeps parts of the line; `create: true`.
- `blockinfile`: `marker: '<!-- {mark} ap: NAME -->'` in the comment
  style of the file; `insertafter`/`insertbefore`; `prepend_newline`,
  `append_newline`; `state: absent` removes. Use it for a block that
  you manage again later; it leaves its markers in the file.
- `replace`: every match; `^`/`$` per line; `after`/`before` limit the
  range; no `replace:` deletes; groups `\1`, `\g<name>`.
- Whole files: `copy` with `src` (bytes) or `content` (a template);
  `force: false` writes only a missing file.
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
  `register` (`r.results` in a loop); `include_tasks`; `include_role`;
  `tags`.

An example with patterns only: find the files, edit, report, verify.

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

## Traps of inline values

- Write every multi-line value as `|2`: its text starts 2 columns past
  its key, and the file gets it at the key's column. Do not add `-` or
  `+`: a `|2-` block drops the last newline, and two lines join.
- With `replace`, match whole lines: end the regexp with `\n`, so the
  `|2` block (which ends in one `\n`) puts the line end back.
- `replace` output that matches its regexp changes again on each run.
  Use `\b`: `'\bpool\b'` does not match `pooling` or `repool`.
- `lineinfile` `line` is one line. With `\n` in it, it never matches
  and is added on each run. `lineinfile` with a `regexp` and no match
  appends the line.
- In `replace:` text, `\` starts a group: `\1` before a digit is
  `\g<1>8080`, and one backslash is `\\`. This is why literal text goes
  in files.
- YAML: put a regexp in single quotes, where `''` is one quote
  (`'it''s\s+\bpool\b'`); quote `{{ … }}` values and values with `: `;
  `register: on|yes|no` is a boolean. Quote a whole `that:` item that
  holds `: `.
- `contains` without `read_whole_file: true` matches only at line start.
- A marker without `{mark}` breaks the file. The default `#` marker is
  wrong in Markdown and Go.
- `(?m)` goes only in `after` of `replace`, not in `before`.
- `find` `excludes` matches names, not folders.
- In `--check`: `command`, `shell`, and `uri` are skipped (add
  `check_mode: false` to reads); a task fails if it needs a file or
  folder that an earlier task makes; `lookup('file')` sees the old file.
- No module makes its target folder: `file: {state: directory}` first.
- `git` with `depth: 1` and a tag fails on rerun: add `update: false`.
- `failed_when` gives an unclear message: `register`, then `assert` with
  `fail_msg`.
- Never `become`, `pause`, `--step`: `ap` cannot answer prompts.

## Tool

`.agents/ap.py` (stdin, cwd, config, Python), `.agents/ansible.cfg`
(it finds roles in `.agents/roles`),
`.agents/ansible_callback_plugins/agent_md.py` (output). `ap.py` patches
`Playbook.load` and `DataLoader`. After an Ansible upgrade, test a
relative path: a wrong folder shows as "does not exist".
