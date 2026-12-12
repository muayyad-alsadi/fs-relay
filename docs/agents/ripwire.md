# Ripwire: find docs and navigate code

Read this file before you search the code or the docs. The key words MUST,
MUST NOT, SHOULD, SHOULD NOT, and MAY are used as in RFC 2119 and RFC 8174.

Ripwire is required. `just lint` fails when it is not on `PATH`. Get it
from https://github.com/redhat-et/ripwire/releases.

Ripwire indexes the Go code and the Markdown docs in this repo. It answers
with the symbol, the file, and the line. You SHOULD use it before you `Read`
a whole file, `rg`, `grep`, or `find`. Run each command from the repo root. Add
`--legend=compact` after your first call.

## Not sure which command fits

```bash
ripwire . --help-task="who calls physicalAbs"
```

It recommends one command and shows why. It does not run the command.

## Find documentation

| Question | Command |
|---|---|
| Which doc talks about a topic? | `ripwire . --recall="resolve limits"` |
| Which docs name a symbol? | `ripwire . --mentions=SYM` |
| Where is an error text or a key? | `ripwire . --grep='rerun with'` |

`--recall` serves the best sections of `SPEC.md`, `ROADMAP.md`, `docs/`,
and `goals/`. It is faster than reading those files in full.

## Navigate code

| Question | Command |
|---|---|
| Where is a symbol defined? | `ripwire . --defs=NAME` |
| What code does a task touch? | `ripwire . --for="token file reading"` |
| Show one function and its callees | `ripwire . --expand=SYM` |
| Who calls it (one hop)? | `ripwire . --callers=SYM` |
| What does it call? | `ripwire . --callees=SYM` |
| Every read, write, and call site | `ripwire . --uses=SYM` |
| How does A reach B? | `ripwire . --path=A,B` |
| How do A, B, and C connect? | `ripwire . --connect=A,B,C` |

When a name has more than one definition, use the `sel=` value that
`--defs` prints. Example: `cmd/fs-relay/installdir.go:physicalAbs`.

To keep an answer short:

- `--for`: add `--signatures-only` or `--token-budget=4000`. `--for`
  ignores `--max-tokens`.
- `--recall`, `--connect`, and the default map: add `--max-tokens=4000`.

## Before you change a symbol

You MUST check the blast radius before you change or delete a symbol that
has callers. `--callers` is one hop only. It is not enough.

| Question | Command |
|---|---|
| What breaks, through all hops? | `ripwire . --impact=SYM` |
| Which tests reach a file? | `ripwire . --affected=FILE1,FILE2` |

## Before you say "done"

| Question | Command |
|---|---|
| Did my edit change a contract? | `ripwire . --edit-check=SYM` |
| What did my change make worse? | `just lint` |

`just lint` runs `ripwire . --quality-delta`. It compares the working tree
with `HEAD`, so old code does not fail it. It fails when:

- existing code gets worse (ripwire exits with status 2), or
- a new or changed function goes over the complexity bar (ccx 15) or the
  nesting bar (4 levels).

Fix the row. Accept a row only when the fix is wrong, not when it is
work. "Later" is not a reason.

## Accepted findings

`.ripwire_quality_acks` lists the findings that the project accepted. An
accepted row stops failing `just lint` until it gets worse than when it was
accepted. Then it fails again.

`just lint` compares the working tree with `HEAD`. After a commit, an
accepted finding is part of `HEAD`, so ripwire no longer reports it. A row
is needed only for the change that adds the finding. Remove rows from older
changes: git history keeps the record.

- Only a human accepts a finding. An agent MUST NOT run `just ack` or
  `ripwire --quality-ack`, and MUST NOT edit `.ripwire_quality_acks`.
- When a row fails and the fix is wrong, the agent stops. It tells the
  human why, and suggests the exact `just ack` command with a reason. The
  human decides and runs it.
- Accept only a row that fails `just lint`. Other rows do not block, so
  they need no entry.
- Use `just ack KIND PATH "REASON"`. It accepts the rows of one kind in one
  file, shows them, and asks for confirmation. It refuses to run without a
  terminal. `ripwire --quality-ack` accepts every open row at once, with
  one reason, so do not use it.
- The reason MUST be at least 30 characters and MUST name where the
  decision is recorded: a limit (`L5`), an issue (`#12` or a URL), or a file
  (`docs/`, `goals/`, `SPEC.md`, `ROADMAP.md`, `AGENTS.md`).
- `just lint` checks every row added since `main`, so a row added another
  way also fails.
- Copy each new row into the PR description. A human reviewer approves
  each one.
- `just lint` does not check generated code or the CI workflow YAML
  (`.github/workflows/`), so they need no rows.

## Generated code

`internal/wire/fsrelay_generated.go` comes from `just flatc`. Ripwire has no
setting to skip a committed file, so each command must skip it:

- `just lint` and `just complexity` skip it already.
- Navigation shows it. That is useful when you need a FlatBuffers accessor.
  To leave it out, add `--exclude=_generated.go`, for example
  `ripwire . --for="<task>" --exclude=_generated.go`.
- You MUST NOT edit it. Change `internal/wire/fsrelay.fbs`, then run
  `just flatc`.

```bash
just ack short-horizon-churn internal/local/resolve.go \
  "L5: one public step rule replaces the distinct-prefix rule (docs/limits.md)"
```

## Code quality

| Question | Command |
|---|---|
| Where do bugs likely hide? | `ripwire . --hotspots` |
| Which functions are most complex? | `just complexity <package>` |
| Which complex code has no test? | `ripwire . --metrics --top-k=2000` |
| A full quality report (no gate) | `ripwire . --quality-panel` |

`--hotspots` ranks files by churn × ccx. A row with a high `ccx=` and no
`tested=` is untested logic. Write a test before you change it. Complexity
grows with size: use it to choose where to look, not as a verdict.

## Limits

- Call edges are matched by name. A row with `amb=` is a guess. Read the
  source at that call before you rely on it.
- Each count is a floor, not a total.
- A call through a table is not a call edge. `--impact` stops at a function
  that the `operations` table in `internal/local/call.go` dispatches, such
  as `setlk`. `--callers=setlk` shows the table entry as `value_refs`. To
  find the tests, use `--affected=FILE`, not `radius_tested` from `--impact`.
- These gaps are reported upstream in
  https://github.com/redhat-et/ripwire/issues/1027. When a new ripwire
  release fixes one, remove its line here.
- Ripwire shows structure. It does not replace `just check` or
  `just verify`.
