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
- Agents SHOULD act (edit files, download, unarchive, call APIs) by
  running `.agents/ap.py <<'YML'` with Ansible tasks on stdin. When you
  act in another way, say why in your report. This covers new files
  (`copy` with `content`), deletes (`file: state: absent`), and every
  edit you would make with `Write`, `Edit`, `sed`, `rm`, or a Python
  heredoc.
  A delete MUST be `file: {path: P, state: absent}`, never `rm -rf`:
  the agent's safety check can block `rm -rf` on a path it cannot
  read, such as a path in a variable.
  - It is idempotent: a second run reports `Changed 0`.
  - One batch can loop, find, edit, and report.
  - Put many tasks in one batch: one round trip.
  - Optionally pass `--check --diff` to preview.
  - One Bash call can run the batch with `--check --diff`, and then
    without it. The apply then runs before you read the diff.
  - After a batch that edits files, SHOULD run it again with `--check`
    in the same call (see the second example). It MUST report
    `Changed 0`; a task that still changes would edit again on each
    run.
  - `just roles` lists the roles in `.agents/roles` and their vars.
  - Common modules: `replace`, `lineinfile`, `blockinfile` (with
    `insertafter`), `copy` (with `content` in Jinja2, including
    `from_json` and `to_nice_json`), `community.general.xml` (with
    `xpath`), `community.general.ini_file`, `debug`, and `slurp`.
  - SHOULD write every multi-line value as `|2`. Indent its text 2
    columns past its key; the file gets it at the key's column. Do
    not add `-` or `+`, and do not use `>`, unless the file must not
    end in a newline.
  - With `replace`, SHOULD match whole lines: end the regexp with
    `\n`, so the `|2` block (which ends in one `\n`) puts the line
    end back. To change text inside one line, use a quoted one-line
    string, not a block.
  - Task keywords: `when`, `register`, `loop`, `check_mode`,
    `changed_when`, `failed_when`.
  - SHOULD validate edits (when possible) with the likes of `validate: 'python3 -m json.tool %s'`, `validate: 'jq -e . %s >/dev/null'`, `validate: 'xmllint --noout %s'`, ...
  - At the end, SHOULD have an `assert` task with a list of `that`
    and a `fail_msg`. Assert the joint between old and new text, not
    only the new text: `is search('new last line\n  next old line')`.
  - Literal text MUST NOT go inline in a batch. Literal text is code,
    or any text with `\`, `{{`, `{%`, `{#`, `$`, a backtick, a tab, or
    a quote. Inline, it passes through YAML, Jinja2, and a regexp, and
    each of them can change it. Do this instead (see the example):
    - MUST write the new text to a file with a quoted heredoc:
      `cat > "$d/1.new" <<'AP_TEXT_END'`. The tag MUST NOT be a line
      of the text: never `EOF` or `YML`. Use `AP_TEXT_END2` when the
      text shows this rule.
    - MUST cut the old text from the file, and MUST NOT type it again:
      `sed -n '12,20p' FILE > "$d/1.old"`.
    - MUST use `printf` for text without a final newline, or with CRLF:
      `printf '%s' 'text' > "$d/1.new"`. A delete: `: > "$d/1.new"`.
    - MUST pass the folder with `ap.py -e "d=$d"`, and MUST keep the
      batch tag quoted (`<<'YML'`). After the last run, MUST remove
      the folder with `ap.py`, not `rm -rf` (see the example).
    - MUST change text with the `text_replace` role, and MUST make a
      new file with `copy: {src: '{{ d }}/f', dest: PATH}`. MUST NOT
      put literal text in `replace:`, `content:`, `block:`, or `line:`.
    - Your tool call turns `\uXXXX` into its character. MUST write that
      text with `printf '\134u00e9'`.
  - Inline values are allowed only for short text without those
    characters: a regexp pattern, a key, a version number.
  - Details: [ansible.md](docs/agents/ansible.md).

```bash
# literal text goes in files; the quoted tag keeps every byte
d=$(mktemp -d)
cat > "$d/1.old" <<'AP_TEXT_END'
	return err
AP_TEXT_END
cat > "$d/1.new" <<'AP_TEXT_END'
	return fmt.Errorf("open: %w", err)
AP_TEXT_END
.agents/ap.py -e "d=$d" <<'YML'
# set a key: replace the line, or add it
- lineinfile: {path: .env, regexp: '^PORT=', line: 'PORT=8080'}
# one line for each item; make the file if it is missing
- lineinfile: {path: .gitignore, line: '{{ item }}', create: true}
  loop: [/dist/, '*.log', .env]
# add a block at the end; a second run replaces it, not adds it
- blockinfile:
    path: README.md
    marker: '<!-- {mark} ap: license -->'
    insertafter: EOF
    block: |2
      ## License

      MIT
# write a new file; force: false keeps a file that exists
- copy:
    dest: docs/notes.md
    force: false
    content: |2
      # Notes

      Port: 8080.
# replace literal text, byte for byte: no escapes, no regexp
- include_role: {name: text_replace}
  vars:
    edits:
      - {path: cmd/fs-relay/main.go, old: '{{ d }}/1.old', new: '{{ d }}/1.new'}
# move Go functions by name with the go_move role (`just roles`)
- include_role: {name: go_move}
  vars: {go_src: internal/local/file.go, go_dest: internal/local/file_linux.go}
  loop: [copyLoop, spliceAll]
  loop_control: {loop_var: go_func}
# check the result; skip in --check, where files are not changed yet
- assert:
    that:
      - "'PORT=8080' in lookup('file', '.env')"
      - "'## License' in lookup('file', 'README.md')"
      - "'open: %w' in lookup('file', 'cmd/fs-relay/main.go')"
      - "'func copyLoop' in lookup('file', 'internal/local/file_linux.go')"
    fail_msg: an edit did not land
  when: not ansible_check_mode
YML
.agents/ap.py -e "d=$d" <<<'- file: {path: "{{ d }}", state: absent}'
```

```bash
# keep the batch in $t, apply it, then rerun it with --check: the rerun
# writes nothing and MUST print "Changed 0"
t=$(cat <<'YML'
- lineinfile: {path: .env, regexp: '^PORT=', line: 'PORT=8080'}
- lineinfile: {path: .gitignore, line: .env, create: true}
YML
)
.agents/ap.py <<<"$t" && .agents/ap.py --check <<<"$t" | tail -1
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
