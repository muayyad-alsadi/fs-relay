# `aaah` Reference (Go)

`aaah` runs idempotent Ansible task lists for authoring code edits, creates,
refactors, and deletes (`pip3 install -U 'aaah[golang]>=0.4.8'`). Bundled roles and their
vars are listed below; do not run `aaah --roles`.

## `aaah`-Specific Behavior

- **JSONL, raw blocks, or bare YAML on stdin:** pipe one JSON object per line
  (`aaah <<'JSONL'`), named raw blocks (`<<< @name` … `>>> @name` bound to any
  key via `"@key": "name"`), or `- ...` YAML tasks (`aaah <<'YML'`).
  Full playbooks also work.
- **One list per chore:** put every file change in one task list.
- **Direct fast actions:** use `aider_edit`, `text_replace`, `copy`, `file`, `go_move`,
  `go_refactor`, and `go_restructure` directly (`include_role` also works).
  Prefer `text_replace` over `blockinfile` unless comment markers are wanted.
- **Automatic idempotency check:** every run applies, then reruns `--check`
  and exits 2 if any task still changes (`--no-verify` or `AAAH_NO_VERIFY=1` to opt out).
- **Token-minimal output:** clean runs print one line (`changed N, ok N, skipped 0, failed 0`).
- **Auto-validation & auto-mkdir:** `copy` creates missing parent directories and
  keeps literal `{{ }}` / `${{ }}` untouched unless Ansible vars are in scope.
  Both `copy` and `text_replace` validate `.py`, `.go`, `.json`, `.yml`,
  `.xml`, `.svg`, and `.ini` before atomic write (`validate: false` to opt out).
- **External state & recovery:** failed stdin batches and `text_replace`/`copy`
  undo snapshots stay outside the repo (`aaah --retry [--from-failed]`, `aaah undo [--list]`).

## Bundled Roles

- `aider_edit`: full-line Aider `SEARCH/REPLACE` blocks (file path above each block).
  Vars: `blocks`, `validate`?, `autofix`?, `atomic`?.
- `text_replace`: literal substring byte-for-byte edits.
  Vars: `edits`, `validate`?, `autofix`?, `atomic`?, `replace_all`?.
- `go_move`: move one Go function or method to another file, creating the
  destination and fixing imports. Vars: `go_src`, `go_dest`, `go_func`.
- `go_refactor`: module-wide Go AST refactor with `gopls` and `go fix`.
  Vars: `op`, `path`, `symbol`?, `to`?, `lines`?, `expr`?, `root`?.
- `go_restructure`: rewrite Go code patterns with `gofmt -r` or `rsc.io/rf`.
  Vars: `pattern`?, `goal`?, `paths`?, `script`?, `root`?.

## Recipes

### 1. Literal edits & file creation (`text_replace`, `copy`, `file`)

```bash
aaah <<'JSONL'
{"copy": {"dest": "docs/status.html", "content": "<title>{{ .Title }}</title>\n"}}
{"text_replace": {"autofix": true, "edits": [{"path": "cmd/app/main.go", "old_text": "\treturn err\n", "new_text": "\treturn fmt.Errorf(\"open: %w\", err)\n"}, {"path": "README.md", "old_text": "## Draft\n", "new_text": ""}]}}
{"file": {"path": "old/notes.txt", "state": "absent"}}
JSONL
```

JSON strings are literal: `\n` is a newline, `\t` is a tab, `\"` is a quote, and
`{{ }}` needs no `!unsafe`. That is why JSONL is the default for tasks that
embed Go code.

### 2. Go AST refactors (`go_move`, `go_refactor`, `go_restructure`)

Symbols accept `Func`, `Type`, `Type.Method`, `Type.Field`, `Func:var`, or
`Type.Method:var`.

```bash
aaah <<'JSONL'
{"go_move": {"go_src": "internal/local/file.go", "go_dest": "internal/local/file_linux.go", "go_func": "copyLoop"}}
{"go_refactor": {"op": "rename", "path": "internal/local/file.go", "symbol": "Tree.WriteAt", "to": "writeAt"}}
{"go_refactor": {"op": "extract", "path": "internal/local/file.go", "lines": "40-55", "to": "openNoFollow"}}
{"go_refactor": {"op": "imports", "path": "internal/local/file.go"}}
{"go_refactor": {"op": "modernize", "path": "./internal/local"}}
{"go_restructure": {"pattern": "interface{}", "goal": "any", "paths": ["internal/local"]}}
JSONL
```

### 3. Literal braces with Ansible variables

In JSONL, `{{ }}` inside a JSON string stays literal; no `!unsafe` is needed.
In YAML, wrap literal `{{ }}` in `!unsafe` or `{% raw %}...{% endraw %}` when
`-e` or task `vars` are in scope. Literal `replace` needs
`{{ old | regex_escape }}` and doubled backslashes.
