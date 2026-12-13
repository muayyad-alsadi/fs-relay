# `ap`: act with Ansible tasks

**Batch all related edits, Go refactors, deletes, and checks into one
`.agents/ap.py --verify <<'YML'` call.** Use `text_replace` for literal
edits, `go_move` / `go_refactor` / `go_restructure` for Go refactors,
and end with an `assert`.

See [AGENTS.md](../../AGENTS.md) for the repo rules.

## Run and verify in one call

- **One round trip:** `.agents/ap.py --verify <<'YML'` runs tasks on
  `localhost` from `$PWD`, then reruns `--check` in the same process
  (fails with exit 2 if `--check` still changes anything).
- **Quote the tag:** always use `<<'YML'` so the shell does not expand
  `$` or backticks.
- **Flags:** `--check --diff` (preview), `-e k=v` (vars), `--cleanup "$d"`
  (deletes temp dir `$d` when done), or `.agents/ap.py site.yml`.
- **Safe deletes:** use `file: {path: P, state: absent}`, never `rm -rf`.
- **Validate and assert:** add `validate:` (`gofmt -e %s`,
  `python3 -m json.tool %s`, or `xmllint --noout %s`). End with `assert`
  (`when: not ansible_check_mode`) checking what changed and what skipped.

<!-- BEGIN ap: roles -->
## Reuse with roles

A role does a job that a few inline tasks cannot do safely. Use one with `include_role` and its vars (see the example in AGENTS.md). `just roles` prints this list; `just roles-doc` writes it here.

Propose a new role when a job repeats, or when it needs care, as `go_move` does for a Go function. Put it in `.agents/roles/NAME/`: `meta/argument_specs.yml` (a `short_description` and the vars, so `just roles` lists it), `tasks/main.yml`, a helper in `files/`, and `tests/test.yml` (run by `just test-agents`). Ask the user before you add it. When the user agrees, add it, run `just test-agents`, and then run `just roles-doc`.

- `go_move`: Move one Go function or method to another Go file. Vars: `go_dest`, `go_func`, `go_src`.
- `go_refactor`: Refactor Go code across the module with gopls and go fix. Vars: `expr`?, `lines`?, `op`, `path`, `root`?, `symbol`?, `to`?.
- `go_restructure`: Rewrite Go code patterns with gofmt -r or rsc.io/rf. Vars: `goal`?, `paths`?, `pattern`?, `root`?, `script`?.
- `text_replace`: Replace literal text byte for byte (inline or from files); fails on 0 or 2+ matches. Vars: `edits`.
<!-- END ap: roles -->

## Recipes

### 1. Literal Go edits (`text_replace`)

Prefer `text_replace` over Ansible's `replace`. It runs all edits in one
atomic batch, handles Go `{ }`, tabs, and backticks byte for byte, and reports
`Changed 0` when the new text is already present (add an `assert` if the new
text could already appear elsewhere; otherwise it fails on 0 or 2+ matches of
the old text).

- **Short edits:** pass inline `old_text` and `new_text` with `!unsafe`.
- **Large blocks:** cut old text into `$d/1.old`, write new text to
  `$d/1.new`, pass `old` and `new`, and add `--cleanup "$d"`.

```bash
.agents/ap.py --verify <<'YML'
- include_role: {name: text_replace}
  vars:
    edits:
      - path: cmd/fs-relay/main.go
        old_text: !unsafe "\treturn err\n"
        new_text: !unsafe "\treturn fmt.Errorf(\"open: %w\", err)\n"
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
