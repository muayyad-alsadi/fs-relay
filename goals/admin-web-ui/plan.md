# Plan: Admin web UI

Read `goal.md` and `facts.md` first. Read `docs/agents/golang.md` before you edit a `.go` file. Work on a feature branch. Use ripwire before you search, and `aaah` to change files. Write each test before its code.

## Execution Steps

- [x] **T0 — Decisions**: Ask the user about D1 (sign-in) and D2 (on by default). Write the result in `goal.md`. The first version used the defaults, because the user started the goal without an answer. The user answered later on 2026-12-25, and `goal.md` has the answers. Claim the goal: `sila goals claim admin-web-ui --agent=<name>`.
- [x] **T1 — `internal/local/browse.go`**: Add `Namespaces`, `ReadDirRel`, and `WriteFileRel` with the invariants in `facts.md`.
  1. `ReadDirRel` keeps only the smallest `limit` names after `after` while it scans, then stats only those. It does not call `assign`.
  2. `WriteFileRel` streams first, syncs the file, then takes `Tree.op` for the publish step. It checks `ctx` while it copies.
  3. `WriteFileRel` returns no change when the parent has no inode number.
  4. Tests for A1 to A5, with a table of rejection paths. Run them on Linux; the macOS CI job runs them on a Mac.
- [x] **T2 — `hub.snapshot`**: Copy `room.live` under `h.mu`. Cut the signature from the ID. Sort by ID. Test A7 with one `ws` and one `join` mount, and test that a mount that left is not in the list.
- [x] **T3 — Sign-in**: In `ui_session.go`, make and check the cookie, with an injected clock for the expiry test. Put `/ui/` on an outer mux, and keep every other route behind `withToken` as it is now. Wrap the `/ui/` routes in `http.CrossOriginProtection`. Limit the size of the sign-in body. Log a wrong token in the same way as `rejectToken`. Tests for A8.
- [x] **T4 — Page API**: In `ui.go`, add the routes from `facts.md`. Reuse `setHTTPFileHeaders`, `writeHTTPFileErr`, and `writeNamespaceErr`. Add `Content-Disposition` and `nosniff` to the download. After an upload, pass the changes to `h.evict`. Tests for A6 and A9.
- [x] **T5 — Page**: Write `index.html`, `app.js`, and `app.css` under `cmd/fs-relay/ui/`, embedded with `go:embed`. Match the look of the welcome page, and link to `/ui/` from it. Show upload progress and clear errors, and make it work with a keyboard and on a phone. Do the manual checks A10 and A11. Done by a script with headless Chrome and two real Linux mounts; see `evidence.md`.
- [x] **T6 — Docs**: `SPEC.md` (routes, cookie, upload rules), `ROADMAP.md` (move the item to Done), `README.md` (how to open the page, and a smoke checklist step), and `docs/changelog.d/admin-web-ui.md`. Write the README and the fragment for a sysadmin.
- [x] **T7 — Verify**: Run `just lint`, `just complexity internal/local`, `just complexity cmd/fs-relay`, and `just verify`. Run `just bench` for the server before and after, to show that the other routes are not slower. Write `evidence.md` with test names, the manual checks as run or not run, the memory writes, and a standalone `Verdict: PASS` line.
- [x] **T8 — Closure**: Commit with `feat(ui): ... [goal: admin-web-ui]`. Run `sila goals certify admin-web-ui --evidence=goals/admin-web-ui/evidence.md`, then `sila goals`. Commit the receipts. Check that `sila goals --json` reports `verified` and that `git status` is clean. Ask the user before a push.
