# Plan: macOS client

Read `facts.md` and `goal.md` first. Work on a branch from `main`. Do T0 on
`main` before any other change, because it is the baseline.

## Written in stone

Share as much of the client code and the wire endpoints as possible between
Linux and macOS: one node tree, one `mount`, one set of methods.

**MUST NOT make the Linux client slower.** This is checked, not promised:

1. A platform difference is a `_linux.go`/`_darwin.go` file, or a constant
   or function defined in one. No `runtime.GOOS`, no flag, no field read at
   run time to pick a platform.
2. A shared function may test a per-platform constant (`if statfsTTL > 0`).
   The compiler removes that branch on Linux, where the constant is 0. A
   test of a variable or a struct field is not allowed on a Linux hot path.
3. The Linux hot functions keep their compiled size (T8 step 1). A moved
   function keeps its size too.
4. Linux benchmarks from T0 do not regress (T8 step 2).
5. Nothing new runs per call on the Linux LOOKUP, read, write, or readdir
   path: no check, no copy, no allocation, no lock.

Linux keeps `splice(2)` and `copy_file_range(2)`. `route` still returns
`viaRawPipe` when `spliceMax > 0`. The server's `/raw` splices and
`copyfilerange` stay on the Linux binary.

On Darwin, `spliceCeiling` is 0, so `route` never returns `viaRawPipe` and a
large read takes `viaRawBuf`: one copy from the socket into the buffer that
goes to macFUSE. A large write takes `viaRawWrite`, as on Linux. Darwin
negotiates FUSE minor 19, so the Mac kernel never sends `COPY_FILE_RANGE`.
A Mac copy is reads and writes. `node.CopyFileRange` stays shared and is
not reached on a Mac.

## How to read the tree

Agents and subagents use ripwire before opening files or searching docs.
Open a file only at the line ripwire returns.

- Orient once per session: `ripwire . --for="<the task>"`.
- Then add `--legend=compact` to every call.
- Before moving or changing a function, run both:
  `ripwire . --impact=<sym> --legend=compact` and
  `ripwire . --uses=<sym> --legend=compact`.
- A body: `ripwire . --expand=<sym> --legend=compact`.
- Docs and this goal: `ripwire . --recall="<question>"` and
  `ripwire . --mentions=<sym> --legend=compact`.
- A literal: `ripwire . --grep="<text>" --legend=compact`.
- Before calling a task done: `ripwire . --quality-delta`. It must not exit 2.
- After the doc edits: ripwire `doc_drift`. Fix live drift this change caused.
  Leave a dated record as a dated record.

Symbols each task must run `--impact` and `--uses` on before editing:

| Task | Symbols |
|------|---------|
| T1 | `lookup`, `Tree.assign`, `Tree.abs`, `oneName`, `putParams`, `operations` |
| T2 | `route`, `spliceCeiling`, `handle.readPipe`, `Raw.ReadToPipe`, `spliceMove`, `lazyUnmount`, `busyError` |
| T3 | `run`, `mountOptions`, `attachRaw`, `node.Statfs` |
| T4 | `runBindSelfUpdate`, `extractBindBinary`, `resolveBindAssetChecksum` |

## Execution Steps

- [x] **T0 - Linux baseline, on `main`**
  - Goal: numbers and sizes to compare against in T8.
  - Files: `cmd/fs-relay-bind/bench_test.go`, `internal/wire/wire_test.go`, `internal/local/local_test.go`.
  - Requirements:
    1. Add benchmarks. Each uses only the public surface or the package's existing test fakes. None mounts.
       - `BenchmarkRoute` over reads and writes below, inside, and above the raw window. It is now `BenchmarkRouteSpread`, eight calls per iteration; see T8.
       - `BenchmarkParamsRoundTrip` for a `lookup` and a `read` `Params`, encode then decode.
       - `BenchmarkLookup` in `internal/local` on a `t.TempDir()` tree, 4 levels deep.
    2. Run `just bench > baseline.txt` on `main` with the benchmarks applied. The recipe's defaults are the packages and count this goal used.
    3. Build `fs-relay-bind` for Linux amd64 with the release flags and save `go tool nm -size` for: `main.route`, `main.spliceCeiling`, `main.(*handle).Read`, `main.(*handle).readPipe`, `main.(*handle).readBuf`, `main.(*node).Lookup`, `main.(*dirHandle).Lookup`, `main.(*node).Statfs`, `fs-relay/internal/client.spliceMove`, `fs-relay/internal/client.(*Raw).ReadToPipe`.
    4. Keep both files under `goals/macos-client/` as `baseline-bench.txt` and `baseline-nm.txt`.
  - Acceptance:
    - AC-0.1: both files exist and came from the `main` commit named in their first line.

- [x] **T1 - `resolve` on the server, beside `lookup`**
  - Goal: one batch call from paths to inodes, for path-based clients: the libfuse 2 high-level API on Linux, older Python bindings such as fusepy, and later FSKit or scripted clients. `lookup` is not touched.
  - Who it is for, in code and docs:
    1. The doc comment on `wire.Resolve` and on the handler in `internal/local/resolve.go` says: `resolve` is for path-based clients, such as the libfuse 2 high-level API, older Python bindings like fusepy, and FSKit. `fs-relay-bind` is inode-based and uses `lookup`.
    2. The same sentence opens the `resolve` entry in `SPEC.md`.
  - Files: `internal/wire/fsrelay.fbs`, `internal/wire/wire.go`, `internal/wire/fb.go`, `internal/local/resolve.go` (new), `internal/local/call.go`, `SPEC.md`.
  - Wire:
    1. Method name `resolve`, constant `wire.Resolve`.
    2. `Params` gains `Paths []string` and `WithParents bool`. `Result` gains `Paths []string`, `Inodes []uint64`, and `NotFound []string`. `Result` has no `Inodes` field today; `Params.Inodes` is a different table.
    3. New schema fields go at the end of their tables. Existing field ids do not move.
    4. `putParams` and the result encoder write a new field only when it is set. A `lookup` or `read` message is byte-identical to `main`. A golden test asserts that.
    5. Regenerate `fsrelay_generated.go` with `just flatc`. Do not hand-edit it.
  - Validation. Any failure fails the whole call:
    1. `len(Paths)` is 1 to `wire.MaxReads`. Otherwise `EINVAL`.
    2. A path is relative. A leading `/`, a trailing `/`, an empty component (`a//b`), `.`, `..`, or NUL is `EINVAL`. Each component goes through `oneName`.
    3. Duplicate paths are allowed and answered once.
    4. After de-duplication, the distinct components walked are at most `wire.MaxReads`. Otherwise `EINVAL`. The client splits the batch. There is no silent trim.
  - Walk:
    1. Sort `Paths` with `slices.Sort`, byte order. A prefix sorts before its extensions, so `foo` precedes `foo/bar`. Do not write a sort.
    2. Run inside `t.withR`, as `lookup` does. Never hold `t.mu` across a stat. `assign` takes it briefly, as now.
    3. Resolve the namespace root's real path once per call. Walk each distinct prefix once, with `Lstat`, from that root. Do not call `abs` per component: it runs `EvalSymlinks` twice each time.
    4. Never follow a symlink. A component that exists but is not a directory, including a symlink, is returned if `WithParents` asks for it. The walk does not go below it. The first path under it is a gap.
    5. A missing component is a gap. The gap is the shortest missing prefix. It goes in `NotFound` once. Paths below it are not listed.
    6. Every existing component gets its inode from `assign`, so it equals what `lookup` returns for the same name.
    7. A path in the inode map that is gone on disk is a gap. Its map entry stays, as with `lookup` today. Only unlink, rmdir, and rename call `forget`.
  - Result:
    1. `Paths` and `Inodes` are parallel, sorted in byte order, distinct.
    2. With `WithParents` false, they hold only requested paths that exist. With it true, they also hold every existing ancestor. The root is never listed. It is inode 1.
    3. `NotFound` is sorted and distinct.
    4. No attributes. A caller uses `getattr` with the inode.
  - Cost: at most `wire.MaxReads` `Lstat` calls and one `EvalSymlinks` per call. Result slices are allocated once at the distinct-component count.
  - Acceptance (table-driven, `internal/local`, `t.TempDir()`):
    - AC-1.1: `resolve(["dir"])` returns the inode `lookup(1, "dir")` returns. In either order.
    - AC-1.2: with `ham` missing, `foo/bar/ham` and `foo/bar/ham/spam` give `NotFound == ["foo/bar/ham"]`.
    - AC-1.3: with `ham` missing and `hammer` present, `foo/bar/hammer` is found.
    - AC-1.4: `foo/link/x`, where `link` is a symlink to a directory inside the namespace, gives `NotFound == ["foo/link/x"]`. With `WithParents`, `foo/link` is in `Paths`.
    - AC-1.5: a symlink that points outside the namespace is never followed.
    - AC-1.6: 33 paths, `a/../b`, `/a`, `a/`, `a//b`, and a NUL each give `EINVAL`.
    - AC-1.7: one 33-component path gives `EINVAL`.
    - AC-1.8: `foo/bar`, `foo`, `foo/bar/ham` in that order reply `foo`, `foo/bar`, `foo/bar/ham`. The same request already sorted replies the same.
    - AC-1.9: `resolve` and `rename` run concurrently under `go test -race` with no race and no torn inode.
    - AC-1.10: golden wire cases for a `resolve` request and result, and an unchanged golden for `lookup`.
    - AC-1.11: `BenchmarkResolve` of one 32-component path against 32 `lookup` calls is recorded in evidence.

- [x] **T2 - Darwin build of the client**
  - Goal: `GOOS=darwin CGO_ENABLED=0 go build ./cmd/fs-relay-bind` succeeds for `arm64` and `amd64`.
  - Files: `cmd/fs-relay-bind/route.go`, `route_linux.go`, `route_darwin.go`, `internal/client/raw.go`, `internal/client/raw_linux.go`, `cmd/fs-relay-bind/cli.go`, `unmount_linux.go`, `unmount_darwin.go`.
  - Requirements:
    1. Move `spliceCeiling` and `handle.readPipe` from `route.go` to `route_linux.go` unchanged. `route`, `rawWindow`, `rawConn`, `spliceMax`, and `isTransport` stay in `route.go`.
    2. `route_darwin.go`: `spliceCeiling` returns 0. `readPipe` returns `nil, 0, false`. It is not reached, because `route` never picks `viaRawPipe` when the ceiling is 0.
    3. Move `Raw.ReadToPipe`, `spliceToPipe`, and `spliceMove` from `internal/client/raw.go` to `raw_linux.go` unchanged. The dup helper and `waitSocket` stay shared.
    4. Move `lazyUnmount` to `unmount_linux.go` unchanged. `unmount_darwin.go`: run `diskutil unmount force <mnt>`, then fall back to `syscall.Unmount(mnt, syscall.MNT_FORCE)`.
    5. The command in the busy messages is a per-platform constant, `unmountHint`: `fusermount3 -uz` on Linux, `diskutil unmount force` on Darwin. `busyError` and the interrupt message use it. The Linux text is unchanged.
    6. Do not build `./cmd/fs-relay` for Darwin.
    7. `go list -deps ./cmd/fs-relay-bind` does not contain `fs-relay/internal/local`. A test asserts it, so the client cannot start to depend on the server package.
  - Acceptance:
    - AC-2.1: the Darwin client builds with cgo off for `arm64` and `amd64`.
    - AC-2.2: `GOOS=darwin go vet ./cmd/fs-relay-bind ./internal/client ./internal/wire` is clean on Linux.
    - AC-2.3: `go test ./...` and `go test -race ./...` pass on Linux, including the splice tests.
    - AC-2.4: the moved functions have the same `nm -size` as in `baseline-nm.txt`.
    - AC-2.5: a table test of `route` with `spliceMax == 0` never returns `viaRawPipe`.

- [x] **T3 - Darwin mount**
  - Goal: the same node tree mounts through macFUSE with Mac-specific options, and every failure is a message, not a crash.
  - Files: `cmd/fs-relay-bind/main.go`, `mount_linux.go`, `mount_darwin.go`, `macfuse.go`, `node.go`.
  - Requirements:
    1. `main.go` keeps one `mount` path. `mountOptions` stays shared and then calls `platformOptions(opts, ns)`. Linux's `platformOptions` does nothing. The Linux options are unchanged.
    2. Darwin's `platformOptions` adds `noappledouble` and `volname=<namespace>` to `opts.MountOptions.Options`. `EnableLocks` stays true and shared. The lock code is the same on both platforms.
    3. `macfuse.go`, untagged so Linux CI tests it: `findMountHelper(paths []string) (string, error)` stats each path in order. `macfuseHelpers` lists the two paths go-fuse uses (see facts). `howtoURL` is built from `bindUpdateRepo`: `https://github.com/` + repo + `/blob/main/docs/howto-macos.md`.
    4. On Darwin, `run` calls `findMountHelper` before dialing the server. If it fails, `run` returns an error that says macFUSE is not installed and gives `howtoURL`. `main` prints it and exits 1. No `log.Fatal`, no panic, no stack trace.
    5. On Darwin, if `fs.Mount` fails after the helper was found, the error is wrapped with the same URL. The usual cause is a kernel extension that is not approved yet.
    6. Statfs cache: `statfsTTL` is a per-platform constant, 0 on Linux and 1 s on Darwin. `node.Statfs` reuses the last answer while it is younger than `statfsTTL`. With 0, the compiler removes the check. macOS sends `STATFS` continuously.
    7. Locks: after `fs.Mount` on Darwin, read the negotiated INIT flags from the go-fuse server. If neither `CAP_POSIX_LOCKS` nor `CAP_FLOCK_LOCKS` was accepted, print one warning: locks on this mount are local to this Mac, update macFUSE to 5.5.0 or newer, and the howto URL. Do not fail the mount. If go-fuse does not expose the negotiated flags, record that in evidence, and the howto states the 5.5.0 requirement.
    8. Lock release: macFUSE 5.5.0 sends close-time unlocks explicitly instead of inferring them from flush or release. Check with `--impact` on `handle.releaseOwners` and the server lock table that an explicit unlock followed by release is a no-op, not an error.
    9. Notify: `kernel.drop` keeps ignoring the `NotifyEntry` result. If the kernel extension does not support it, coherence falls back to the 1 s attribute and entry timeouts. Docs say so. No retry loop.
  - Acceptance:
    - AC-3.1: a table test of `findMountHelper` over `t.TempDir()`: first present, second present, none present. The none-present error contains `howtoURL`.
    - AC-3.2: `howtoURL` equals `https://github.com/muayyad-alsadi/fs-relay/blob/main/docs/howto-macos.md`.
    - AC-3.3: on Linux, `mountOptions` returns the same `fs.Options` as `main`. A test compares them field by field.
    - AC-3.4: a `node.Statfs` test with a fake caller and `statfsTTL > 0` makes one call for two requests inside the TTL. On Linux it makes two.
    - AC-3.5: `node.Statfs` keeps its `nm -size` on Linux.
    - AC-3.6: a table test of the lock-capability check: both bits, one bit, neither. Only neither warns, and the warning contains `howtoURL`.
    - AC-3.7: a `local` test: unlock a range, then release the same owner. No error and no lock left.

- [x] **T4 - `fs-relay-bind update` on a Mac**
  - Goal: self-update finds and installs the universal client.
  - Files: `cmd/fs-relay-bind/update.go`, `update_test.go`.
  - Requirements:
    1. The asset name is a per-platform function. Linux: `fs-relay-linux-<arch>.tar.gz`, unchanged. Darwin: `fs-relay-macos-universal.zip` for both arches.
    2. Extraction is a per-platform function. Linux keeps `extractBindBinary`. Darwin reads the zip with `archive/zip` and takes the entry named exactly `fs-relay-bind`. Reject any other path, a directory, a symlink, or an entry over `bindUpdateMaxBytes`.
    3. The checksum steps are shared and unchanged: GitHub asset digest, then `checksums.txt`.
    4. The swapped binary is mode 0755 whatever mode the zip entry holds.
    5. On Darwin there is no sibling `fs-relay`. The update replaces only `fs-relay-bind`.
  - Acceptance:
    - AC-4.1: a test serves a fake release with a zip built in the test. The zip extractor returns the binary, and rejects `../fs-relay-bind`, a symlink, and an oversized entry.
    - AC-4.2: the Linux update tests pass unchanged.

- [x] **T5 - CI and the universal zip**
  - Goal: every pull request proves the Darwin client builds and its tests pass. A tag publishes the zip and one `checksums.txt`.
  - Files: `justfile`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`.
  - justfile:
    1. `darwin_bins := "fs-relay-bind ./cmd/fs-relay-bind"`, one pair per line like `bins`. A future Darwin server is one more line.
    2. `darwin-slices`: on Linux, for `arm64` and `amd64`, build each `darwin_bins` entry with `CGO_ENABLED=0 GOOS=darwin`, the same `-trimpath` and version `ldflags` as `_bin`, into `dist/darwin-<arch>/`.
    3. `check-darwin`: `GOOS=darwin go vet` for `./cmd/fs-relay-bind ./internal/client ./internal/wire`, both arches.
    4. `test-client`: `go test -race ./cmd/fs-relay-bind ./internal/client ./internal/wire`. This list never includes `./internal/local` or `./cmd/fs-relay`.
    5. `macos-zip`: macOS only. For each `darwin_bins` name, `lipo -create -output dist/macos/<name> dist/darwin-arm64/<name> dist/darwin-amd64/<name>`. `lipo -archs` must list both `x86_64` and `arm64`. `codesign --verify --arch arm64` must pass. Then `ditto -c -k --norsrc --noextattr dist/macos dist/fs-relay-macos-universal.zip`.
    6. `release` keeps writing the Linux tarballs. It no longer writes `checksums.txt`. `checksums` writes it over `fs-relay-linux-*.tar.gz` and `fs-relay-macos-universal.zip`.
  - ci.yml:
    1. The existing `test` and `race` jobs are unchanged.
    2. New `darwin` job on `ubuntu-latest`: `just check-darwin` and `just darwin-slices`. Upload `dist/darwin-*` as an artifact.
    3. New `macos` job on `macos-15`, `needs: darwin`: `just test-client`, then download the slices and `just macos-zip`. No server package, no mount, no `go test ./...`.
  - release.yml:
    1. `linux` job: `just release` and `just darwin-slices`. Upload both.
    2. `macos` job, `needs: linux`: `just macos-zip`. Upload the zip.
    3. `publish` job on `ubuntu-latest`, `needs: [linux, macos]`: download all, `just checksums`, then `action-gh-release` with `dist/*.tar.gz`, `dist/*.zip`, `dist/checksums.txt`.
  - Acceptance:
    - AC-5.1: `lipo -archs` on the binary inside the zip lists both `x86_64` and `arm64`.
    - AC-5.2: `ditto -x -k` lists `fs-relay-bind`, mode 0755, and nothing else.
    - AC-5.3: each Linux archive still lists `fs-relay` and `fs-relay-bind`.
    - AC-5.4: `checksums.txt` has three lines and `sha256sum -c` passes.
    - AC-5.5: `actionlint` is clean on both workflow files, if it is installed. Evidence says which.

- [x] **T6 - Docs, then drift**
  - Files: `SPEC.md`, `ROADMAP.md`, `README.md`, `docs/howto-macos.md`.
  - Requirements:
    1. `SPEC.md`: add `resolve` under Methods with the validation, walk, and result rules from T1. Open with who it is for: path-based clients such as the libfuse 2 high-level API, older Python bindings like fusepy, and FSKit. Say `fs-relay-bind` does not send it, because it is inode-based. At line 270, out of scope becomes a macOS server, not macOS. Add a macOS client note: locks are shared with other mounts on macFUSE 5.5.0 or newer and are local to the Mac before that, timed locks are not supported, changes from another mount show within the 1 s timeout if notify is unsupported, Finder files are refused.
    2. `ROADMAP.md`: replace lines 79, 100, and 118 with what shipped. Record the run: date, commit, the T8 commands and results. FSKit goes under Coming Next with its gate: a stable go-fuse v3 and the Mac notify result from T7.
    3. `docs/howto-macos.md`, for a sysadmin: the server runs on Linux and the Mac runs only the mount. Supported macOS versions per the macFUSE release. Install macFUSE from its official site; this project does not bundle it. Apple silicon: Recovery, Reduced Security, allow kernel extensions, reboot, approve in Privacy & Security. Check: the helper exists at its path. Download, unzip with `ditto -x -k`, and remove the quarantine flag with `xattr -d com.apple.quarantine fs-relay-bind`, because the binary is not notarized. Run, unmount with `diskutil unmount force`, update with `fs-relay-bind update`. macFUSE 5.5.0 or newer is required for locks that other mounts see. Limits: on older macFUSE, locks are local to the Mac and SQLite across a Mac mount and another mount is not safe; the coherence window; no extended attributes.
    4. `README.md`: install line for the zip and a link to the howto. No package names, wire layout, function names, or Mac numbers.
    5. Run ripwire `doc_drift`. Fix live drift from this change.
  - Acceptance:
    - AC-6.1: `doc_drift` reports no new live drift in the files this goal edited.
    - AC-6.2: `grep -n "Nothing in this tree runs on macOS" ROADMAP.md` prints nothing.
    - AC-6.3: the URL in `howtoURL` resolves to the file in this commit's tree.

- [x] **T7 - Manual Mac checks (README smoke checklist)**
  - Goal: the facts hosted CI cannot produce. Add them to the README smoke checklist. Run them if a Mac is available. Otherwise evidence says "not run".
  - Checks:
    1. No macFUSE: the message and exit 1.
    2. macFUSE installed, extension not approved: the message names the howto.
    3. Mount, list, read a file above the raw window, write one, unmount.
    4. Two mounts of one namespace, one Mac and one Linux: write on Linux, read on the Mac within 1 s. Record whether `NotifyEntry` took effect sooner.
    5. Open Finder on the mount. No `._*` or `.DS_Store` appears in the Linux data directory.
    6. `fs-relay-bind update` from the previous release.
    7. Locks on macFUSE 5.5.0 or newer: hold `flock` and an `fcntl` range lock on the Mac, then try the same lock from a Linux mount. It must block or fail with `EAGAIN`. Release on the Mac, and the Linux attempt must then succeed. Repeat in the other direction. Close the file without unlocking on the Mac, and the Linux lock must then succeed.
    8. Locks on macFUSE older than 5.5.0, if available: the mount warns once.
  - Acceptance:
    - AC-7.1: evidence lists each check as passed, failed, or not run. Check 4's result is copied into `ROADMAP.md`.

- [x] **T8 - Linux non-regression and quality gate**
  - Requirements:
    1. Rebuild Linux amd64 with the release flags. `go tool nm -size` for every symbol in `baseline-nm.txt` matches. A difference fails the goal until it is explained in evidence and judged neutral by a benchmark.
    2. Rerun the T0 benchmark command. `benchstat baseline-bench.txt branch-bench.txt` shows no regression at p < 0.05 above 2%. For `route`, compare `BenchmarkRouteSpread` against `route-bench-main.txt`, which was recorded with the same eight-call workload; `baseline-bench.txt` holds the old one-call `BenchmarkRoute` and does not compare.
    3. Rerun the Linux comparison behind the README table, with the command recorded in `ROADMAP.md`. Record it there. The README number moves only if this run is a new published number.
    4. `ripwire . --quality-delta` does not exit 2. Run `ripwire . --edit-check=<sym>` for each moved symbol.
  - Acceptance:
    - AC-8.1: the four results are in `evidence.md`, with a standalone `Verdict: PASS` line.

## Code quality

These come from `AGENTS.md` and apply to every task.

- Five packages. No new package. The resolve walk is `internal/local/resolve.go`.
- Platform code lives in `_linux.go`/`_darwin.go` files. A Darwin file never imports `github.com/hanwen/go-fuse/v2/splice`. A Linux file never changes when only Darwin behavior changes.
- No new interface. `platformOptions`, `spliceCeiling`, `unmountHint`, `statfsTTL`, and the asset functions are functions or constants, one per platform.
- No package-level mutable state. `macfuseHelpers` and `howtoURL` are constants or are built in a function.
- Functions under about 40 lines, nesting under four levels. `run` is already 97 lines with complexity 25. Do not grow it. The Darwin preflight is one call.
- Errors are returned and wrapped with context. `main` prints once. Nothing logs and returns.
- Every new exported identifier has a doc comment. Files stay under 1,000 lines, generated code excluded.
- Tests are table-driven, use `t.TempDir()` and `t.Helper()`, and have no `time.Sleep`. The statfs TTL test uses an injected clock or a TTL compared against a recorded time, not a sleep.
- Moves are moves. A function that changes file does not change body in the same commit.
- Commit order: T0, T1, T2, T3, T4, T5, T6, then T7 and T8 evidence. Each commit passes `just check`.

## Performance

- Linux: the written-in-stone rules, checked by T0 and T8.
- Wire: a `lookup` or `read` message is the same bytes as on `main` (AC-1.10). New fields are written only when set.
- Server `resolve`: bounded by `wire.MaxReads` `Lstat` calls and one `EvalSymlinks`. No per-component `abs`. Sort is `slices.Sort`, linear on sorted input. One allocation per result slice.
- Mac reads: `viaRawBuf`, one copy. `iosize` follows `MaxWrite` (1 MiB).
- Mac metadata: `statfsTTL` of 1 s removes the `STATFS` stream. `noappledouble` removes the `._*` and `.DS_Store` lookups and writes.
- Mac coherence: the 1 s attribute and entry timeouts bound staleness if notify does nothing. T7 check 4 measures it.

## Definition of done

```
just verify
just darwin-slices
just release
ripwire . --quality-delta
```

On a `macos-15` runner, `just test-client` and `just macos-zip` pass.
