# `ap`: act with Ansible tasks

**Make all file creates, edits, Go refactors, and deletes through
`.agents/ap.py <<'YML'`.** Use `- text_replace:` (in-process, ~0.8 s) for
literal edits and `go_move` / `go_refactor` / `go_restructure` for Go
refactors.

See [AGENTS.md](../../AGENTS.md) for the repo rules.

## Run, validate, and verify

- **Plain run vs `--verify`:** use `.agents/ap.py <<'YML'` for pure
  `copy`, `text_replace`, and `file` batches (atomic `count == 1` +
  `validate:` already guards them). Use `.agents/ap.py --verify <<'YML'`
  when a batch includes `lineinfile`, `blockinfile`, `replace`, or AST
  refactors (`--verify` reruns `--check` in the same process, automatically
  skipping `assert` and read-only `changed_when: false` `command`/`shell`
  tasks, and fails with exit 2 if anything still changes).
- **Quote the tag:** always use `<<'YML'` so the shell does not expand
  `$` or backticks.
- **Flags:** `--check --diff` (preview), `-e k=v` (vars), `--cleanup "$d"`
  (deletes temp dir `$d` when done), or `.agents/ap.py site.yml`.
- **Safe deletes:** use `file: {path: P, state: absent}`, never `rm -rf`.
- **Always validate Go files:** pass `validate: 'gofmt -e %s'` on `.go`
  `copy` and `text_replace` tasks (and `python3 -m json.tool %s` /
  `xmllint --noout %s` for JSON/XML). Failed validation rolls back
  before touching the target file.

<!-- BEGIN ap: roles -->
## Reuse with roles

A role does a job that a few inline tasks cannot do safely. Use one with `include_role` and its vars (see the example in AGENTS.md). `just roles` prints this list; `just roles-doc` writes it here.

Propose a new role when a job repeats, or when it needs care, as `go_move` does for a Go function. Put it in `.agents/roles/NAME/`: `meta/argument_specs.yml` (a `short_description` and the vars, so `just roles` lists it), `tasks/main.yml`, a helper in `files/`, and `tests/test.yml` (run by `just test-agents`). Ask the user before you add it. When the user agrees, add it, run `just test-agents`, and then run `just roles-doc`.

- `go_move`: Move one Go function or method to another Go file. Vars: `go_dest`, `go_func`, `go_src`.
- `go_refactor`: Refactor Go code across the module with gopls and go fix. Vars: `expr`?, `lines`?, `op`, `path`, `root`?, `symbol`?, `to`?.
- `go_restructure`: Rewrite Go code patterns with gofmt -r or rsc.io/rf. Vars: `goal`?, `paths`?, `pattern`?, `root`?, `script`?.
- `text_replace`: Replace literal text byte for byte (inline or from files); fails on 0 or 2+ matches. Vars: `edits`, `validate`?.
<!-- END ap: roles -->

## Recipes

### 1. Literal Go edits (`text_replace`)

Use the direct `- text_replace:` action (in-process; skips role and
subprocess overhead). It runs all edits in one atomic batch, handles Go
`{ }`, tabs, and backticks byte for byte, validates modified files before
replacing them when `validate:` is set, and reports `Changed 0` when the
new text is already present (otherwise failing loudly on 0 or 2+ matches).

- **Short, unindented edits:** pass inline `old_text` and `new_text` with
  `!unsafe`. To delete a block, set `new_text: ""` (or `new_text: !unsafe ""`).
- **Large or indented multi-line blocks:** write exact bytes to `$d/1.old`
  and `$d/1.new`, pass `old` and `new`, and add `--cleanup "$d"`. YAML
  `!unsafe |2` strips 2 spaces past the parent key (`old_text:`), so
  leading code spaces must be added on top of that (`key_col + 2 +
  code_indent`). On a 0-match failure, `text_replace` prints an
  indent-shift hint when shifting spaces yields a unique match.

```bash
.agents/ap.py <<'YML'
- text_replace:
    validate: 'gofmt -e %s'
    edits:
      - path: cmd/fs-relay/main.go
        old_text: !unsafe "\treturn err\n"
        new_text: !unsafe "\treturn fmt.Errorf(\"open: %w\", err)\n"
      - path: cmd/fs-relay/main.go
        old_text: !unsafe "\t// old note\n"
        new_text: ""
YML
```

### 2. Go refactors (`go_move`, `go_refactor`, `go_restructure`)

All three support `--check`, report `Changed 0` on a second run, and
auto-run pinned `gopls`/`rf` via `go run` when not on `PATH`. Pass Go
symbol names (`Func`, `Type`, `Type.Method`, `Type.Field`, `Func:var`,
`Type.Method:var`), line ranges (`40-55`), or `lines` + `expr` (e.g.
`lines: '13', expr: 'x * 2'` for `extract_var`/`extract_const`).

```bash
.agents/ap.py --verify <<'YML'
# move same-package declarations between files
- include_role: {name: go_move}
  vars: {go_src: internal/local/file.go, go_dest: internal/local/file_linux.go, go_func: copyLoop}
# scope- and type-aware refactors across the module (gopls / go fix)
- include_role: {name: go_refactor}
  vars: {op: rename, path: internal/local/file.go, symbol: 'Tree.WriteAt', to: writeAt}
- include_role: {name: go_refactor}
  vars: {op: remove_unused_param, path: internal/local/file.go, symbol: 'openFile:flags'}
- include_role: {name: go_refactor}
  vars: {op: extract, path: internal/local/file.go, lines: '40-55', to: openNoFollow}
- include_role: {name: go_refactor}
  vars: {op: invert_if, path: internal/local/file.go, lines: '25'}
- include_role: {name: go_refactor}
  vars: {op: inline, path: internal/local/file.go, lines: '18:10'}
- include_role: {name: go_refactor}
  vars: {op: fill_struct, path: internal/local/file.go, lines: '30:12'}
- include_role: {name: go_refactor}
  vars: {op: fill_switch, path: internal/local/file.go, lines: '60:2'}
- include_role: {name: go_refactor}
  vars: {op: imports, path: internal/local/file.go}
- include_role: {name: go_refactor}
  vars: {op: modernize, path: './internal/local'}
# pattern rewrites: gofmt -r (fast) or rsc.io/rf script (type-aware)
- include_role: {name: go_restructure}
  vars: {pattern: !unsafe 'interface{}', goal: any, paths: [internal/local]}
- include_role: {name: go_restructure}
  vars:
    script: !unsafe |2
      ex {
        import "fmt"
        var err error
        fmt.Errorf("%v", err) -> fmt.Errorf("%w", err)
      }
YML
```

### 3. Built-in modules, Go braces, and escaping (secondary)

| Module | Use for |
| --- | --- |
| `copy` | New file (`force: false`, `content: !unsafe \|2`, `validate: 'gofmt -e %s'`) |
| `lineinfile` | Single key/line (`regexp:` + `line:`, or `search_string:` for literal) |
| `blockinfile` | Managed block (`marker: '<!-- {mark} ap: NAME -->'`, `insertafter:`) |
| `replace` | Regex across all matches (needs `regex_escape` for literal text) |
| `file` | `state: directory\|absent\|link\|touch` |

Go single braces (`struct{}{}`, `interface{}`) are safe inside `!unsafe`.
When mixing Ansible vars with Go template `{{ }}` (do not use `!unsafe`):

```bash
.agents/ap.py --verify -e "port=8080" <<'YML'
- lineinfile:
    path: config.tmpl
    search_string: !unsafe 'host={{ .Host }}'
    line: "host={% raw %}{{ .Host }}{% endraw %}:{{ port }}"
- replace:
    path: cmd/fs-relay/main.go
    regexp: '{{ old | regex_escape }}'
    replace: '{{ new.replace("\\", "\\\\") }}'
    validate: 'gofmt -e %s'
  vars:
    old: !unsafe 'fmt.Printf("host={{ .Host }}\n")'
    new: !unsafe 'fmt.Printf("addr={{ .Host }}\n")'
YML
```
