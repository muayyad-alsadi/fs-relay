# Facts: macOS client

Verified 2026-12-09 on a Linux host at `147f7a6`, with ripwire and
`GOOS=darwin` builds. No Mac was used. Nothing was mounted.

## Verified current state

### Build

| Fact | Where |
|------|-------|
| `GOOS=darwin go build ./cmd/fs-relay-bind` stops on the go-fuse `splice` import | `cmd/fs-relay-bind/route.go:12` |
| Past that, `internal/client` fails on Darwin: `unix.Splice`, `SPLICE_F_MOVE`, `SPLICE_F_NONBLOCK` | `internal/client/raw.go:202` `spliceMove` |
| `unix.Dup`, `unix.Poll`, and `POLL*` used by `waitSocket` and the dup helper exist on Darwin | `internal/client/raw.go:187,242` |
| `lazyUnmount` uses `fusermount3 -uz` and `syscall.MNT_DETACH`, which is Linux-only. The busy messages name `fusermount3` | `cmd/fs-relay-bind/cli.go:92,95,102,134` |
| `internal/wire` builds for Darwin as is | `GOOS=darwin go build ./internal/wire` |
| `internal/local` does not build for Darwin (`Statfs_t.Namelen`, `UTIME_*`, `Stat_t.Atim`, `RENAME_NOREPLACE`) | `internal/local/attr.go`, `internal/local/dir.go` |
| `cmd/fs-relay-bind` and `internal/client` do not import `internal/local`. No test in those two packages imports it | `go list -f '{{.Imports}}'`, test-file grep |
| Release builds are Linux only. `_pack` writes `dist/fs-relay-linux-<arch>.tar.gz` with both binaries. `checksums.txt` covers `fs-relay-linux-*.tar.gz` only | `justfile` `release`, `_pack` |
| The release workflow is one `ubuntu-latest` job and uploads `dist/*.tar.gz` and `dist/checksums.txt` | `.github/workflows/release.yml` |
| CI runs `just check`, `just build`, and `just race` on `ubuntu-latest` | `.github/workflows/ci.yml` |
| There is no `docs/` directory | repo root |
| No `func Benchmark` exists in the tree | `grep -rn '^func Benchmark'` |

### Mount and read path

| Fact | Where |
|------|-------|
| `route` returns `viaRawPipe` only when `spliceMax > 0`. `handle.Read` falls back to `viaRawBuf`'s envelope call when a branch returns `ok == false` | `cmd/fs-relay-bind/route.go:26`, `cmd/fs-relay-bind/handle.go:65` |
| `spliceCeiling` is set once in `attachRaw` | `cmd/fs-relay-bind/main.go:144` |
| `readPipe` calls `splice.Get/Done/Drop` | `cmd/fs-relay-bind/route.go:78-95` |
| `mountOptions` sets `EnableLocks`, `DisableXAttrs`, `MaxWrite = wire.MaxWrite` (1 MiB), 1 s attr and entry timeouts, 500 ms negative timeout | `cmd/fs-relay-bind/main.go:147` |
| `node.Statfs` makes one server call per kernel `STATFS`. No cache | `cmd/fs-relay-bind/node.go:311` |
| Coherence calls `NotifyEntry` and `NotifyContent` and ignores their return value | `cmd/fs-relay-bind/cache.go:215,221` `kernel.drop` |

### Directory listing already carries inodes

| Fact | Where |
|------|-------|
| `readdir` returns every entry's inode and full attributes. The inode is assigned during the listing | `internal/local/dir.go:69` `listDir`, `internal/wire/wire.go:194` `Dirent` |
| `dirHandle.Lookup` answers a kernel LOOKUP for a listed name from that listing, with no network call | `cmd/fs-relay-bind/handle.go:260` |
| After a listing, the mount batches `readdirs` for child directories and `reads` for small files, up to `wire.MaxReads` (32) | `cmd/fs-relay-bind/prefetch.go` |

So batching the names of a listing is already done. No current caller holds a list of
paths whose inodes it does not have.

### Server `lookup`

| Fact | Where |
|------|-------|
| `lookup` runs inside `t.withR`, joins with `child`, stats, then calls `assign` | `internal/local/attr.go:43` |
| `assign` takes `t.mu` only to read or insert in `byPath`/`byIno`. No I/O under it | `internal/local/tree.go:218` |
| `oneName` rejects empty, `.`, `..`, `/`, and NUL in a name | `internal/local/path.go` |
| `lookup` keeps a map entry whose file is gone. `forget` runs from unlink, rmdir, and rename only | `internal/local/dir.go:139`, `internal/local/tree.go:251` |
| `abs` runs `filepath.EvalSymlinks` on the namespace root and on the parent directory on every call | `internal/local/path.go` `abs` |

### Self-update

| Fact | Where |
|------|-------|
| `fs-relay-bind update` downloads `fs-relay-<GOOS>-<GOARCH>.tar.gz`. On a Mac that name is `fs-relay-darwin-arm64.tar.gz`, which no release has | `cmd/fs-relay-bind/update.go:140` |
| It verifies the GitHub asset digest and `checksums.txt`, then `extractBindBinary` reads a tar.gz | `cmd/fs-relay-bind/update.go:182,260` |
| The repo slug is the constant `bindUpdateRepo = "muayyad-alsadi/fs-relay"` | `cmd/fs-relay-bind/update.go:25` |

### go-fuse v2.11.0 on Darwin

| Fact | Where |
|------|-------|
| The mount helper is found by `os.Stat` on two absolute paths, not on `PATH`: `/Library/Filesystems/macfuse.fs/Contents/Resources/mount_macfuse`, then `/Library/Filesystems/osxfuse.fs/Contents/Resources/mount_osxfuse`. Missing both is `no FUSE mount utility found` | `fuse/mount_darwin.go:101-114` in the module cache |
| Darwin negotiates protocol minor 19. `COPY_FILE_RANGE` is minor 28, so the Mac kernel never sends it. A Mac copy arrives as reads and writes | `ROADMAP.md` §macOS: Mount |
| Finder writes `.DS_Store` and `._*` AppleDouble files. macFUSE has `noappledouble`, `noapplexattr`, `volname` | `ROADMAP.md` §macOS: Mount |
| Notify on the kernel extension is only tested on Linux upstream | go-fuse `docs/macos.md` |
| go-fuse's macOS notes, dated November 2026, say record locks are unsupported on both backends. That is stale for the kernel extension | go-fuse `docs/macos.md` |
| macFUSE 5.5.0 (2026-10-17), kernel extension: "Add support for remote POSIX and BSD advisory locking, allowing file system servers to coordinate `fcntl(2)` and `flock(2)` locks across clients." POSIX and BSD are negotiated separately. "Local advisory locking remains available when neither capability is enabled." Timed locks and PID-filtered lock queries are unsupported. "Close-time unlocks are sent explicitly instead of being inferred from flush or release requests." Servers must track `lock_owner` apart from the file handle | macFUSE 5.5.0 release notes |
| The release notes do not name the INIT capability bits macFUSE uses for locks. No source says whether FSKit forwards locks | macFUSE releases, FUSE-Backends wiki |
| go-fuse's INIT is shared with Linux: with `EnableLocks`, it accepts `CAP_POSIX_LOCKS` (bit 1) and `CAP_FLOCK_LOCKS` (bit 10) if the kernel offers them. The Darwin protocol minor 19 already has `GETLK`, `SETLK`, `SETLKW` | `fuse/opcode.go:118`, `fuse/types.go:278,287`, `fuse/request_darwin.go:12` |
| Before 5.5.0, or if the capability is not offered, a lock on a Mac mount is held by that Mac only. Other mounts do not see it | macFUSE 5.5.0 release notes |
| go-fuse v3.0.0-rc1 has `fskit.Mount`. Its notify returns `ENOSYS` | `fskit/fskit_darwin.go` at `v3.0.0-rc1` |

### Docs that are wrong once this ships

| Line | Says |
|------|------|
| `SPEC.md:270` | macOS is out of scope |
| `ROADMAP.md:79` | Nothing in this tree runs on macOS yet |
| `ROADMAP.md:100` | The Darwin build stops at the splice import |
| `ROADMAP.md:118` | `-raw` stays off while the splice import does not build |

## PhotoCraft layout (read 2026-12-09)

PhotoCraft v0.24.4 ships `photocraft-0.24.4-macos-universal.dmg` for the app and
`photocraft-cli-0.24.4-macos-universal.zip` for the CLI. `packaging/macos/package.sh`
builds `aarch64-apple-darwin` and `x86_64-apple-darwin`, joins them with `lipo`, and
zips the CLI. The `.dmg` is the drag-to-Applications image for `PhotoCraft.app`. A bare
Mach-O cannot hold a stapled notarization ticket; Apple allows one on an `.app`, a
`.dmg`, or a `.pkg`. PhotoCraft signs the CLI, zips it, and sends the zip to
`notarytool`. Gatekeeper looks the ticket up online the first time a quarantined copy
runs. Their nightly workflow builds only an unsigned Apple-silicon `.app` zip.

The Go linker ad-hoc signs `darwin/arm64` executables. `lipo -create` keeps each
slice's signature. An arm64 Mac refuses to run an arm64 slice with no signature.

## Git Pin Points
- goal claimed: `147f7a6`
- goal first verification passed: `b1b0e7e`
- goal last verification passed: `b1b0e7e`
