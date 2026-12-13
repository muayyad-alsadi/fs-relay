# AGENTS.md

Rules for agents that work in this repo. `SPEC.md` holds the design.

The key words MUST, MUST NOT, SHOULD, SHOULD NOT, and MAY are used as in
RFC 2119 and RFC 8174. When you depart from a SHOULD, say so and why in the PR.

## Required reading

- Before you edit any `.go` file, you MUST read
  [docs/agents/golang.md](docs/agents/golang.md). After you edit, you MUST
  run `just lint`, then `just complexity <package>` for each package you
  changed. A function you touched that is marked `!` is over the bar: split
  it. See [Commands](#commands).
- You MUST NOT run `rg`, `grep`, `find`, `git grep`, or `ls -R`, and you
  MUST NOT search the code or the docs in any other way, until you have
  run ripwire for the same question. Use another tool only when ripwire
  does not answer it, and say so in your report. Ripwire searches the
  code and the docs of this repo. For more, read
  [docs/agents/ripwire.md](docs/agents/ripwire.md).
  - `ripwire . --recall="<topic>"`: find the doc sections on a topic.
  - `ripwire . --for="<task>"`: find the code a task touches. Add
    `--signatures-only` or `--token-budget=2000` to keep it short.
  - `ripwire . --callers=SYM` and `--callees=SYM`: one hop up or down.
  - `ripwire . --impact=SYM`: the blast radius, before you change SYM.
  - A hook enforces this in Claude Code, Codex, Cursor, Gemini CLI, and
    OpenCode: a search before any ripwire call in the session is
    blocked, with the reason. A search that reads a pipe
    (`cmd | grep x`) passes. All configs call one script,
    `.agents/hooks/ripwire-first.py`; change the rule only there.
- Agents MUST make all file creates, edits, refactors, and deletes
  through `.agents/ap.py <<'YML'`. Do not fall back to native file-edit
  or `rm` tools unless `ap.py` itself fails to run; if you depart, quote
  the error in your report. See
  [docs/agents/ansible.md](docs/agents/ansible.md) for details and `just
  roles` for available roles.
  - **One round trip:** put all related edits, deletes, and validations in
    one batch.
  - **Safe deletes:** MUST use `file: {path: P, state: absent}`, never
    `rm -rf`.
  - **Literal Go edits (fast, in-process):** use the `- text_replace:`
    action directly (`old_text`/`new_text` with `!unsafe` for short,
    unindented edits; `new_text: ""` deletes a block; `old`/`new` files +
    `--cleanup "$d"` for large or indented multi-line blocks). Note that
    YAML `!unsafe |2` strips 2 spaces past the parent key, so add leading
    code spaces on top of that—or use `old`/`new` files instead of
    counting spaces. `text_replace` runs in-process (~0.8 s), fails loudly
    on 0 or 2+ matches (printing an indent-shift hint when only spaces
    differ), and supports `validate: 'gofmt -e %s'` before atomic write.
  - **Go refactors:** use `go_move` (move decls between files),
    `go_refactor` (`rename`, `extract`, `extract_method`, `extract_var` /
    `extract_const` via `lines`+`expr`, `inline`,
    `remove_unused_param`, `invert_if`, `fill_struct`, `fill_switch`,
    `imports`, `modernize`, `fix_all`), and `go_restructure` (`gofmt -r`
    or `rsc.io/rf` `script`).
  - **Validate vs `--verify`:** always pass `validate: 'gofmt -e %s'` on
    `.go` `copy` and `text_replace` tasks (catches syntax errors before
    `just test`). Pass `--verify` when a batch includes `lineinfile`,
    `blockinfile`, `replace`, or AST refactors (`go_move`, `go_refactor`,
    `go_restructure`); plain `.agents/ap.py <<'YML'` is enough for pure
    `copy`/`text_replace`/`file` batches. During `--verify` pass 2, `ap.py`
    automatically skips `assert` and read-only (`changed_when: false`)
    `command`/`shell` tasks so they run only once.

```bash
# Fast literal Go edit + delete (in-process text_replace + gofmt validation)
.agents/ap.py <<'YML'
- text_replace:
    validate: 'gofmt -e %s'
    edits:
      - path: cmd/fs-relay/main.go
        old_text: !unsafe "\treturn err\n"
        new_text: !unsafe "\treturn fmt.Errorf(\"open: %w\", err)\n"
      - path: README.md
        old_text: !unsafe "## Draft\n"
        new_text: ""
YML

# Stateful batch (lineinfile, blockinfile, refactors): use --verify
.agents/ap.py --verify <<'YML'
- copy:
    dest: internal/local/notes.go
    force: false
    validate: 'gofmt -e %s'
    content: !unsafe |2
      package local

      const defaultPort = 8080
  register: created
- text_replace:
    validate: 'gofmt -e %s'
    edits:
      - path: cmd/fs-relay/main.go
        old_text: !unsafe "\treturn err\n"
        new_text: !unsafe "\treturn fmt.Errorf(\"open: %w\", err)\n"
- lineinfile: {path: .env, regexp: '^PORT=', line: 'PORT=8080', create: true}
- blockinfile:
    path: README.md
    marker: '<!-- {mark} ap: notes -->'
    insertafter: EOF
    block: !unsafe |2
      ## Notes
- include_role: {name: go_move}
  vars: {go_src: internal/local/file.go, go_dest: internal/local/file_linux.go, go_func: copyLoop}
- include_role: {name: go_refactor}
  vars: {op: rename, path: internal/local/file.go, symbol: 'openFile:p', to: path}
- include_role: {name: go_restructure}
  vars: {pattern: !unsafe 'interface{}', goal: any, paths: [internal/local]}
- file: {path: tmp/old.txt, state: absent}
- debug: {msg: "skipped optional step"}
  when: false
  register: optional_step
- assert:
    that:
      - "created.changed or 'defaultPort = 8080' in lookup('file', 'internal/local/notes.go')"
      - "'open: %w' in lookup('file', 'cmd/fs-relay/main.go')"
      - "optional_step is skipped"
    fail_msg: batch result mismatch
  when: not ansible_check_mode
YML
```

  - **Secondary — Go braces `{ }`, escaping & mixing Ansible variables:**
    single `{ }` in Go (`struct{}{}`, `interface{}`) is safe inside
    `!unsafe`, while double `{{ }}` (Go templates like `{{ .Host }}`) is
    Jinja2 unless guarded:
    - Pure literal Go code (no Ansible vars): wrap with `!unsafe '...'` or
      `!unsafe |2`. For `replace`, escape with `regex_escape` and double
      backslashes.
    - Ansible vars + literal `{{ }}`: never use `!unsafe`; use
      `{% raw %}...{% endraw %}` (short) or `template` with
      `variable_start_string: '[['` / `variable_end_string: ']]'`.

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
- Sila searches shared memory: lessons, fixes, and decisions from past
  sessions in this project and in other projects. When you are stuck on an
  error, or before you design a fix, you MUST search Sila first. Another Go
  project may have met the same problem.
  - `sila recall "<error text>"`: find how this error was fixed before.
  - `sila search "<q>" --omni`: search past sessions and docs.
  - `sila lesson "<symptom>" --cause=... --fix=...`: record a new fix.
  - `sila prime`: start a session, list the goals.
- Before you create or work on a goal under `goals/`, or write to project
  memory, you MUST read [docs/agents/sila.md](docs/agents/sila.md).
- Ripwire answers "where is it in this repo?". Sila answers "did we solve
  this before, in any project?". Use both before you search by hand.

## Project

`fs-relay` relays FUSE calls over HTTP to a local directory. It is written in
Go. The wire format is FlatBuffers. There are five packages. You MUST NOT add
a sixth.

| Package | Holds |
|---|---|
| `cmd/fs-relay` | the server |
| `cmd/fs-relay-bind` | the mount client |
| `internal/wire` | the codec |
| `internal/local` | every `os` call, inodes, handles, locks, errors |
| `internal/client` | the POST and the websocket |

## Agent Language

Agent must write in ASD-STE100 Simplified Technical English. Use short sentences.
Agent must write for readers who use English as a second language.
Agent must write clearly, as one human talking to another human.

## User-facing text

The README, the welcome page, flags, and errors are for a sysadmin. Say what
fs-relay does, how to run it, and how it compares with other filesystems.
Leave out internals: encodings, package and function names, benchmark clock
times, and exit statuses.

Exceptions:

- The README section on earlier designs is for developers. It says what was
  measured and why the design stays out.
- `ROADMAP.md` records the run behind each published number. The README
  states only the comparison.

## Commands

The `justfile` is the one workflow for people, agents, and CI. You MUST run
housekeeping through `just`, not `go`, `gofmt`, or `flatc` directly. If no
recipe covers a task, add one first.

```bash
just flatc
just lint
just complexity cmd/fs-relay-bind
just check
just build
```

For the full list, run `just` without arguments.

## Tests

- Table-driven. Use `t.Helper()` in helpers and `t.TempDir()` for paths.
  No `time.Sleep`.
- Assert through the public surface of `internal/local` against a real temp
  directory. Use `net/http/httptest` for the HTTP edge.
- A test that needs a real mount is not a unit test. It goes in the README
  smoke checklist.

## Dependencies

Standard library first. Expected: `go-fuse`, `github.com/google/flatbuffers`,
and `golang.org/x/sys/unix`. UUIDv7 is a small local function. You MUST ask
before you add a dependency.

## Changelog

Each change that a user or a contributor can see MUST add one fragment,
`docs/changelog.d/<slug>.md`. Use the branch name as the slug. Fragments
prevent merge conflicts in `CHANGELOG.md`. You MUST NOT edit `CHANGELOG.md`
for an unreleased change.

A fragment holds `### Added`, `### Changed`, `### Deprecated`, `### Removed`,
`### Fixed`, or `### Security` headings, each with bullets. Write each bullet
for the sysadmin: say what they get, not how the code does it.

```markdown
### Fixed

- A Mac mount now reports a busy lock as busy, not as a deadlock.
```

At release, collect the fragments into `CHANGELOG.md`. This deletes them:

```bash
just collect-changelog v0.3.1 slug1 slug2
```

## Done means

- `just verify` passes: gofmt, vet, tests, the race detector, and the macOS
  client vet. CI runs the same recipes.
- `just lint` passes: no new complexity or nesting debt. CI does not run
  it, because CI has no ripwire. Run it before each commit.
- A behavior change updates `SPEC.md` and `ROADMAP.md` in the same change.
- A visible change has a changelog fragment.

## Safety rails

- You MUST NOT push to a remote without consent from the user. Local
  commits are allowed.
- Work on a feature branch.
- You MUST NOT run `gh repo create`. You MUST NOT push to a personal
  namespace. Stop on an auth failure.
- You MUST NOT accept a quality finding. Do not run `just ack` or
  `ripwire --quality-ack`, and do not edit `.ripwire_quality_acks`. When
  `just lint` fails and the fix is wrong, stop and suggest the exact
  `just ack` command to the human. A human reviewer approves it.

## Reports

- Be concise and direct.
- Keep each line and table in terminal Markdown under 80 characters wide.
  Do not hard-wrap a bullet or a link.
- Start with a one-line verdict: "X happens because Y, confirmed by Z".
  Then a short table of evidence and risks, file links, and the next action.
  No 1–5 scores.
- Do not guess a command. Run it and check that it exits with status 0.
