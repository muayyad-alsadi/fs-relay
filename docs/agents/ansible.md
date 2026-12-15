# `aaah` Reference (Go)

`aaah` runs idempotent Ansible task lists for file creates, edits, refactors,
and deletes (`pip3 install aaah`). Bundled roles and their vars are listed
below. Do not run `aaah --roles`.

## `aaah`-Specific Behavior

- **JSONL, raw blocks, or bare YAML on stdin:** pipe one JSON object per line
  (`aaah <<'JSONL'`), named raw blocks (`<<< @name` … `>>> @name` bound to any
  key via `"@key": "name"`), or `- ...` YAML tasks (`aaah <<'YML'`).
  Full playbooks also work.
- **One list per chore:** put every file change in one task list.
- **Direct fast actions:** use `aider_edit`, `text_replace`, `copy`, `file`, `ast_refactor`, and `ast_restructure` directly (`include_role` also
  works). Prefer `text_replace` over `blockinfile` unless comment markers are
  wanted.
- **Automatic idempotency check:** every run applies, then reruns `--check`
  and exits 2 if any task still changes (`--no-verify` or `AAAH_NO_VERIFY=1`
  to opt out).
- **Token-minimal output:** clean runs print one line (`changed N, ok N, skipped 0, failed 0`).
- **Auto-validation & auto-mkdir:** `copy` creates missing parent directories
  and keeps literal `{{ }}` / `${{ }}` untouched unless Ansible vars are in
  scope. Both `copy` and `text_replace` validate `.py`, `.go`, `.js`, `.ts`,
  `.tsx`, `.jsx`, `.json`, `.yml`, `.xml`, `.svg`, and `.ini` before atomic
  write (`validate: false` to opt out).
- **External state & recovery:** failed stdin batches and `text_replace`/`copy`
  undo snapshots stay outside the repo (`aaah --retry [--from-failed]`,
  `aaah undo [--list]`).

## Bundled Roles

- `aider_edit`: full-line Aider `SEARCH/REPLACE` blocks (file path above each block).
  Vars: `blocks`, `validate`?, `autofix`?, `atomic`?.
- `text_replace`: literal substring byte-for-byte edits.
  Vars: `edits`, `validate`?, `autofix`?, `atomic`?, `replace_all`?.
- `ast_refactor`: project-wide AST refactor (language detected from `path`;
  `op: move` auto-creates missing target files/folders).
  Vars: `op`, `path`, `symbol`?, `to`?, `lines`?, `params`?, `docs`?, `expr`?, `root`?.
- `ast_restructure`: project-wide AST pattern rewrite (Python `rope`, Go `gofmt -r` / `rf`).
  Vars: `pattern`?, `goal`?, `paths`?, `args`?, `imports`?, `script`?, `root`?.

## Recipes

### 1. Literal edits & file creation (`text_replace`, `copy`, `file`)

```bash
aaah <<'JSONL'
{"copy": {"dest": "docs/page.html", "content": "<title>{{ title }}</title>\n"}}
{"text_replace": {"autofix": true, "edits": [{"path": "README.md", "old_text": "## Draft\n", "new_text": ""}]}}
{"file": {"path": "old/notes.txt", "state": "absent"}}
JSONL
```

JSON strings are literal: `\n` is a newline, `\"` is a quote, and `{{ }}` needs
no `!unsafe`. That is why JSONL is the default for tasks that embed code.

### Go AST refactors (`ast_refactor`, `ast_restructure`)

Symbols accept `Func`, `Type`, `Type.Method`, `Type.Field`, `Func:var`, or
`Type.Method:var`.

```bash
aaah <<'JSONL'
{"ast_refactor": {"op": "move", "path": "internal/local/file.go", "symbol": "copyLoop", "to": "internal/local/file_linux.go"}}
{"ast_refactor": {"op": "rename", "path": "internal/local/file.go", "symbol": "Tree.WriteAt", "to": "writeAt"}}
{"ast_refactor": {"op": "extract", "path": "internal/local/file.go", "lines": "40-55", "to": "openNoFollow"}}
{"ast_refactor": {"op": "imports", "path": "internal/local/file.go"}}
{"ast_refactor": {"op": "modernize", "path": "./internal/local"}}
{"ast_restructure": {"pattern": "interface{}", "goal": "any", "paths": ["internal/local"]}}
JSONL
```

### Literal braces with Ansible variables

In JSONL, `{{ }}` inside a JSON string stays literal; no `!unsafe` is needed.
In YAML, wrap literal `{{ }}` in `!unsafe` or `{% raw %}...{% endraw %}` when
`-e` or task `vars` are in scope.
