# Goal: Admin web UI: clients, namespaces, and a file browser

## Goal Description

Add a web page to the `fs-relay` server (Issue 48, `ROADMAP.md`, Option 1 of Discussion 41). An admin signs in with the admin token. The page then:

1. **Shows connected mounts**: each namespace, with its connected mounts and how each one connects (`ws` or `join`).
2. **Lists namespaces**: a drop-down of the directories under `-data`.
3. **Browses files**: go down one directory or up one directory, page by page.
4. **Downloads** a regular file, and **uploads** a file into the current directory.
5. **Keeps mounts correct**: after an upload, each connected mount drops its old copy of that name.

The page is part of the one `fs-relay` binary. It uses no JavaScript or CSS framework, no new dependency, and no cgo. The routes `/fs/{ns}`, `/ws/{ns}`, `/raw/{ns}`, and `/http/{ns}/{path...}` keep their behavior.

## Dependencies & Execution Order

- **Mode**: Dependent
- **Depends On**: duckdb-httpfs
- **Sequence**: 12
- **Shape**: ship
- **Tier**: roadmap
- **Memory Protocol**: required

`duckdb-httpfs` is implemented. It gives `OpenReadOnly`, which the download uses.

## Decisions to Confirm Before Dispatch

D1 and D2 change what the user sees or trusts. The user answered on 2026-12-25, after the first version was done with the defaults. The rows below hold the user's answers.

| # | Decision | Default Proposal | Reason |
|---|----------|------------------|--------|
| D1 | Browser sign-in | **User**: a second token for the admin, made the same way as the mount token (`-admin-token`, `-admin-token-file`, or printed), then kept in a cookie or local storage. Built with a cookie: a sign-in form takes the admin token once. The server answers with a signed cookie: `HttpOnly`, `SameSite=Strict`, `Path=/ui`, 12 h life. The cookie never holds the token | A browser cannot send the `Authorization` header when it opens a page or a download link. The other choice, a token in page storage, lets a script read the token and makes a large download pass through page memory |
| D2 | On or off by default | **User**: on, at `/ui/`, unless `-no-ui` is passed | The page has its own token, so a mount's token does not open it |
| D3 | Upload over an existing file | Refuse with `409`. The page then asks, and sends `replace=1` | An accidental overwrite cannot be undone |
| D4 | Upload format | `PUT` with the raw file as the body; `dir` and `name` in the query | The issue allows `PUT` or multipart. `PUT` streams with no form parser. The query keeps `..` away from the path cleaning in `http.ServeMux` |
| D5 | Client ID on the page | Show only the UUID part, before the `.` | The full `<uuid>.<signature>` proves a mount's identity for locks and `/raw`. It MUST NOT leave the server through this page |
| D6 | Large directories | Pages of 1,000 names, sorted, with an `after=<name>` cursor | The server keeps no state and uses memory for one page only |
| D7 | Symlinks | Listed as links. Not opened as directories. Uploads refuse a directory path that has a link in it | Mounts know a directory by its real path. A path through a link would miss the cache drop |

## Out of Scope

- Delete, rename, new directory, and edit in the page.
- Creating a namespace.
- User accounts, roles, or a read-only token.
- The address or connect time of a mount, and counts of open `/raw` connections.
- The page on `fs-relay router`. The router is read-only and answers `404` for `/ui/`.
- TLS. Put Caddy or nginx in front, as today.

## Files to Touch

- internal/local/path.go
- internal/local/browse.go
- internal/local/browse_test.go
- cmd/fs-relay/hub.go
- cmd/fs-relay/serve.go
- cmd/fs-relay/root.go
- cmd/fs-relay/ui.go
- cmd/fs-relay/ui_session.go
- cmd/fs-relay/ui_test.go
- cmd/fs-relay/main.go
- cmd/fs-relay/cli.go
- cmd/fs-relay/token.go
- cmd/fs-relay/httpfs_test.go
- cmd/fs-relay/token_test.go
- cmd/fs-relay/ui/index.html
- cmd/fs-relay/ui/app.js
- cmd/fs-relay/ui/app.css
- SPEC.md
- ROADMAP.md
- README.md
- docs/howto-macos.md
- docs/changelog.d/admin-web-ui.md

Added during the work, because `just lint` refuses duplicate code: `internal/local/path.go` (one shared way to open a directory without a symlink), `httpfs_test.go`, and `token_test.go` (one shared request helper).

## Acceptance Criteria

| # | Criterion | Task | Proof |
|---|-----------|------|-------|
| A1 | The namespace list has only real directories under `-data` with a valid name. It omits files, links, and `.fs-relay.lock` | T1 | Table test in `internal/local/browse_test.go` |
| A2 | A listing gives name, type, size, and time, sorted and paged. A directory larger than one page lists every name exactly once. A listing adds no entry to the inode map | T1 | Tests in `internal/local/browse_test.go` |
| A3 | An upload is atomic. A cut or failed upload leaves the old file unchanged and no temporary file. Without `replace`, an existing name fails, also when two uploads race | T1 | Tests in `internal/local/browse_test.go` |
| A4 | Uploads and listings refuse a name that is empty, `.`, `..`, or has `/` or a NUL; a path that climbs out; and a path through a symlink | T1 | Table test of rejection paths |
| A5 | A slow upload does not block other calls on the server | T1 | Test: hold the upload body open, then finish a `mkdir` through `Tree.Call` |
| A6 | After an upload, a `join` and a `ws` subscriber each get one eviction with the parent inode and the name. A directory that no mount has seen sends none and is not an error | T1, T4 | Tests in `cmd/fs-relay/ui_test.go` |
| A7 | The client list shows the UUID and the transport of each live mount, and no signature | T2 | Test: the reply does not contain the signed ID |
| A8 | With no cookie, a forged cookie, or an expired cookie, each `/ui/api/` route answers `401`. A cross-site `PUT` or `POST` answers `403`. The cookie and the admin token do not open `/fs`, `/ws`, `/raw`, or `/http`, and the mount token does not open the page | T3 | Table test in `cmd/fs-relay/ui_test.go` |
| A9 | A download has `Content-Disposition: attachment` and `nosniff`, supports ranges, and refuses directories and escapes. An uploaded HTML file does not run in the page's origin | T4 | Header and rejection tests |
| A10 | The page works in a browser: sign in, pick a namespace, go down and up, download, upload, overwrite prompt, sign out. A file name with HTML in it shows as text | T5 | Manual check, recorded in `evidence.md` as run or not run |
| A11 | A real mount sees an uploaded file, and the new bytes of a replaced file, with no remount | T5 | README smoke checklist, recorded as run or not run |
| A12 | `SPEC.md`, `ROADMAP.md`, `README.md`, and the changelog fragment describe the page | T6 | Doc review |
| A14 | `-admin-token`, `-admin-token-file`, a printed admin token, and `-no-ui` work; equal tokens and mixed flags are refused | T3 | `TestHubFromFlags`, `TestNoUI` |
| A13 | `just verify`, `just lint`, and `just complexity` on both packages pass | T7 | Exit 0 |

## References

- **GitHub Issue**: [muayyad-alsadi/fs-relay#48](https://github.com/muayyad-alsadi/fs-relay/issues/48)
- **GitHub Discussion**: [muayyad-alsadi/fs-relay#41](https://github.com/muayyad-alsadi/fs-relay/discussions/41)
- **Facts**: [`facts.md`](facts.md)
- **Plan**: [`plan.md`](plan.md)

## Memory Plan

- **Prime**: run `sila prime` at the start.
- **Recall**: run `sila recall "<symptom or question>"` before each design choice. Record the query and the match count.
- **Writes**: record at least one `memo`, `lesson`, or `case` grounded to a file in this goal.
- **Facts**: run `sila facts verify` before certification.
- **Handoff**: run `sila handoff "<summary>" --open="..."` at the end.
- **Evidence**: put a `sila/memory-writes/v1` block under `## Memory Writes` in `evidence.md`.

## Done Condition

1. All tasks in `plan.md` are checked.
2. The work is committed with `[goal: admin-web-ui]` under `feat:`, `fix:`, `refactor:`, `perf:`, or `chore:`.
3. `evidence.md` has a standalone `Verdict: PASS` line, and the goal is certified.
4. `sila goals --json` reports `implemented`, `verified`, and `unverified_count: 0`, with a clean `git status`.
