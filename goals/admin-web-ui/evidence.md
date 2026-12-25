# Evidence: Admin web UI

Verdict: PASS

Host: Linux 7.3.9, Go 1.27.5, Google Chrome (headless), 2026-12-25. Branch `admin-web-ui`.

The verdict covers Linux. No Mac was used; see "Not run".

## Commands

| Command | Result |
|---|---|
| `just verify` (gofmt, vet, tests, race, Darwin vet for arm64 and amd64) | exit 0 |
| `just lint` | exit 0, no gating row |
| `just complexity internal/local`, `just complexity cmd/fs-relay` | highest new function: 13 (bar 15) |
| `just bench . ./cmd/fs-relay 5`, before and after | no slower; table below |
| `sila gate --pre-commit` | 1 failure, `changelog`: it wants an edit of `CHANGELOG.md`. `AGENTS.md` forbids that edit and asks for a fragment, which is in this change |

| Benchmark (median of 5) | Before | After |
|---|---:|---:|
| HTTPFSRange/64KiB | 679491 ns/op | 647865 ns/op |
| HTTPFSRange/1024KiB | 1549114 ns/op | 1409430 ns/op |
| RawRead | 503365 ns/op | 400422 ns/op |

The benchmarks ran on the first version. The admin token change does not touch these routes. The runs before the change were noisy. Read the table as "no loss", not as a gain.

## Acceptance Criteria

| # | Proof | Result |
|---|---|---|
| A1 | `TestNamespaces` | pass |
| A2 | `TestReadDirRelKinds`, `TestReadDirRelPages` | pass |
| A3 | `TestWriteFileRelCutUpload`, `TestWriteFileRelRace`, `TestWriteFileRelStores` | pass |
| A4 | `TestBrowseRefusesPaths`, `TestWriteFileRelRefusesNames`, `TestUIUploadRefusals` | pass |
| A5 | `TestSlowUploadBlocksNobody` | pass |
| A6 | `TestUIUploadEvicts`, `TestWriteFileRelChanges` | pass |
| A7 | `TestUINamespacesHideSignature` | pass |
| A8 | `TestUINeedsSession`, `TestUILogin`, `TestUIRefusesOtherSites` | pass |
| A9 | `TestUIDownload`, `TestUILinks` | pass |
| A10 | Scripted headless Chrome, below | run, pass |
| A11 | Two real mounts, below | run on Linux, pass |
| A12 | `SPEC.md`, `ROADMAP.md`, `README.md`, `docs/changelog.d/admin-web-ui.md` | done |
| A13 | The commands above | pass |
| A14 | `TestHubFromFlags`, `TestNoUI`, and the real binary: default, `-no-ui`, equal tokens | pass |

## Browser and Mount Run (A10, A11)

A script drove Chrome against a real server with two real mounts of one namespace, one over the websocket and one with `-post`. The script is not in the repo. 45 of 45 checks passed on the last run:

- Sign-in: the mount token is refused; sign-in works by keyboard; a script in the page cannot read the token; after sign-out the session is gone.
- Mounts: both are listed, as WebSocket and POST.
- Browsing: down, up, the back button, an empty directory, a change of namespace, and 1,005 files over two pages.
- A file name that holds an `<img onerror>` tag shows as text and runs nothing.
- Download of a text file, an HTML file, and the file with the odd name. The HTML file did not open in the page.
- Upload of a new file with a space, `&`, and a non-ASCII letter in its name; the prompt before a replace; "keep" leaves the old bytes.
- Both mounts read the new file and the replaced bytes within 10 ms of the upload.
- A 300 MiB upload with progress. Peak server memory: 16 to 19 MiB.
- After the reviews: a new first namespace does not change the open one; a slow old listing is dropped; two clicks on "Show more" add one page; a reload on a deleted directory keeps the session and links back; the replace prompt opens in a directory whose name is not UTF-8.
- Both mounts drop the temporary name after a cut upload. A `SIGTERM` during 20 open uploads leaves no temporary file.
- No sideways scroll at 375 px. No script error and no policy error. No temporary file left.

The first run found one fault: the content policy blocked the empty page icon. It is fixed, and the last run is clean.

## Not Run

- The macOS tests of `internal/local` and `cmd/fs-relay`. They compile and pass vet; the macOS CI job runs them after a push.
- Firefox, Safari, and a screen reader.
- A mount on a Mac.

## Open for Review

The user answered D1 (a separate admin token, kept in a cookie) and D2 (on by default, `-no-ui` turns it off) on 2026-12-25. Both are built. CodeRabbit and a `preflight-deep-diff` review read the code on PR #61. Their findings are fixed, with these tests: `TestUploadKeepsMode`, `TestUploadForgetsTemp`, `TestUploadLosesDirectory`, `TestUploadLeftBehind`, `TestWriteFileRelChanges`, `TestUIUploadReportsTemp`, `TestUIUploadStops`, `TestUILoginStalls`, `TestTokenFileOwner`, `TestUILinks`, `TestUIDownload`, and the browser run.

Left as they are: `serveRoot` keeps its boolean parameter, because a second change of `handler` on this branch gates in `just lint`. The router keeps its own token reader.

## Memory Writes

```json
{
  "schema": "sila/memory-writes/v1",
  "goal_slug": "admin-web-ui",
  "prime": {"ran": true},
  "recall": [
    {"query": "admin web ui upload cache eviction", "matches": 5},
    {"query": "atomic upload temp file rename eviction", "matches": 5},
    {"query": "browser cookie session bearer token go", "matches": 5}
  ],
  "memos": [{"id": "fact_fae55902"}],
  "lessons": [],
  "cases": [{"id": "fact_3dfa5f8c"}],
  "facts_verify": {"exit_code": 0},
  "handoff": {"id": "hoff_99a6de395291"}
}
```
