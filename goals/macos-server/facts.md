# Facts: macOS server

Verified 2026-12-12 on a Linux host at `ab142c9`, with ripwire and
`GOOS=darwin GOARCH=arm64 CGO_ENABLED=0` builds. No Mac was used.

## Build on Darwin

`go build -gcflags=-e ./internal/local` for Darwin fails at these lines.
`cmd/fs-relay` cannot be checked until `internal/local` builds.

| Line | Missing on Darwin | Darwin form |
|------|-------------------|-------------|
| `internal/local/attr.go:133` | `Statfs_t.Namelen`, `Statfs_t.Frsize` | `Bsize`, and 255 or `pathconf(_PC_NAME_MAX)` |
| `internal/local/attr.go:205,253,258` | `unix.UTIME_OMIT`, `unix.UTIME_NOW` | Darwin values from `sys/stat.h`; `unix.UtimesNanoAt` exists (`syscall_bsd.go:567`) |
| `internal/local/dir.go:106-108` | `syscall.Stat_t.Atim/Mtim/Ctim` | `Atimespec`, `Mtimespec`, `Ctimespec` |
| `internal/local/dir.go:148,163` | `unix.RENAME_NOREPLACE`, `unix.Renameat2` | `unix.RenameatxNp`, `unix.RENAME_EXCL` (both in `x/sys` v0.49.0) |
| `internal/local/file.go:267` | `unix.CopyFileRange` | none; `unix.Fclonefileat` clones a whole file |
| `internal/local/file.go:321,337,348` | `unix.Splice`, `SPLICE_F_MOVE` | none; `pread`/`pwrite` with a buffer |
| `internal/local/pipe.go:22-27,97` | `unix.Pipe2`, `F_SETPIPE_SZ`, `F_GETPIPE_SZ`, `Splice` | `unix.Pipe`; no pipe size |

`cmd/fs-relay` uses Linux-only calls of its own: `unix.MSG_MORE` and
`local.SpliceMove` in `cmd/fs-relay/raw.go:199,237,246`.

`just check-darwin` vets only `./cmd/fs-relay-bind ./internal/client
./internal/wire`. `darwin_bins` in `justfile` lists only `fs-relay-bind`.

## Wire numbers

The wire carries Linux numbers. On Linux they equal the host constants, so
the server reads and writes them directly. On Darwin they differ.

| Number | Server today | On a Darwin server |
|--------|--------------|--------------------|
| errno | `uint32(n)` of the host errno: `cmd/fs-relay/serve.go:118`, `cmd/fs-relay/ws.go:146`, `cmd/fs-relay/raw.go:186` `errnoCode` | wrong code: EAGAIN is 35 on Darwin, 11 on the wire |
| open flags | `openFlags` tests `syscall.O_TRUNC`, `O_EXCL`, `O_SYNC`: `internal/local/file.go:74` | wrong bits: `O_TRUNC` is `0x400` on Darwin, `0x200` on Linux |
| rename flags | `p.Flags &^ unix.RENAME_NOREPLACE`: `internal/local/dir.go:148` | no constant; wire value 1 must map to `RENAME_EXCL` |
| lock types | `internal/wire/wire.go:87` defines Linux values | already safe |
| file type bits | `syscall.S_IFMT`, `S_IFDIR`, `S_IFREG`, `S_IFLNK` | the same values on both |

The client converts errno and lock types on Darwin:
`cmd/fs-relay-bind/errno_darwin.go` (`linuxErrno` table) and `lockToWire`
in `cmd/fs-relay-bind/lock.go`. The client sends open flags as the kernel
gives them (`cmd/fs-relay-bind/node.go:217,268`).
go-fuse v2.11.0 does not convert open flags on
Darwin: its Darwin files hold only `FOPEN_PURGE_*`, and `print.go` names
flags with the host `os.O_*`. So the Mac client most likely sends Darwin
bits to a Linux server. A T9 run confirms it.

| Flag | Darwin | Linux | A Darwin bit read as Linux |
|------|--------|-------|----------------------------|
| `O_APPEND` | `0x8` | `0x400` | nothing |
| `O_SYNC` | `0x80` | `0x101000` | `O_EXCL` |
| `O_CREAT` | `0x200` | `0x40` | `O_TRUNC` |
| `O_TRUNC` | `0x400` | `0x200` | `O_APPEND` |
| `O_EXCL` | `0x800` | `0x80` | `O_NONBLOCK` |

Values are from `x/sys/unix` v0.49.0 `zerrors_darwin_arm64.go` and
`zerrors_linux.go`. We own both ends, so the fix goes in the client too.

Darwin errno codes with no 1:1 Linux code: `ENOATTR` 93 (Linux
`ENODATA` 61), `ENOTSUP` 45 and `EOPNOTSUPP` 102 (Linux has one,
`EOPNOTSUPP` 95). Source: `x/sys/unix/zerrors_darwin_arm64.go:1682,1704,1707`.

## Server state

| Fact | Where |
|------|-------|
| Record locks live in memory, one table per namespace | `internal/local/lock.go` `Tree.record`, `getlk` |
| Inodes are keyed by the relative path string | `internal/local/tree.go:40` `byPath map[string]uint64`, `assign` at 218 |
| `rename` rejects a move into itself by comparing path strings | `internal/local/dir.go:160` |
| Self-update looks for `fs-relay-<GOOS>-<GOARCH>.tar.gz` | `cmd/fs-relay/update.go:461` |
| Release uploads `dist/fs-relay-linux-*.tar.gz` | `.github/workflows/release.yml:35` |
| The docs say the server runs on Linux only | `SPEC.md:256`, `docs/howto-macos.md:3,43`, `ROADMAP.md:205` |

The macOS default volume (APFS) ignores letter case. It also treats the
NFC and NFD forms of a name as one name. With `byPath` keyed on the
string, `Foo` and `foo`, or NFC `é` and NFD `é`, can get two inodes for
one file.

## Portable already

| Fact | Where |
|------|-------|
| The data-folder lock uses `flock` and `O_NOFOLLOW`. Both exist on Darwin | `internal/local/tree.go:86` `Tree.Lock` |
| Go raises the open-file soft limit at start. On Darwin it caps it at `kern.maxfilesperproc`, not the 256 default | `$GOROOT/src/syscall/rlimit_darwin.go` |
| `unix.Pathconf` exists for Darwin. `x/sys` has no `_PC_*` constants: `_PC_CASE_SENSITIVE` is 11 in `sys/unistd.h` (confirm on a Mac) | `x/sys/unix/zsyscall_darwin_arm64.go` |
| `fcntl(F_GETPATH)` gives the path of an open file. `unix.F_GETPATH` is `0x32`. Whether it returns the stored case and form on APFS is not verified | `x/sys/unix/zerrors_darwin_arm64.go:515` |

## Benchmarks and hot functions

| Fact | Where |
|------|-------|
| `just bench` takes `pattern pkgs count`. Its default `pkgs` is `./cmd/fs-relay-bind ./internal/wire ./internal/local` | `justfile:64` |
| `cmd/fs-relay` has no benchmarks. The server benchmarks are `BenchmarkLookup` and the others in `internal/local/bench_test.go`, and `internal/wire/bench_test.go` | |
| Server hot functions for the nm check: `local.(*Tree).Call`, `local.openFlags`, `local.writeAt`, `local.copyLoop`, `main.rawRead`, `main.spliceIn`, `main.errnoCode` | `internal/local/tree.go:172`, `file.go:75,262,466`, `cmd/fs-relay/raw.go:152,184,231` |
| `openFlags` and `errnoCode` are small; Go may inline them. Then nm does not list them, and their callers' sizes show the change. `-gcflags=-m` shows the inline choice | |

<!-- BEGIN ap: capabilities -->
## What the client needs from the server

| Fact | Where |
|------|-------|
| The raw handshake already sends the server's window: `Fsr-Raw-Min`, `Fsr-Raw-Max`. `min <= 0` turns the raw path off on the client | `cmd/fs-relay/raw.go:117`, `internal/client/raw.go:282`, `cmd/fs-relay-bind/route.go:25`, `SPEC.md:118` |
| The mount dials `/raw` once, at start, before `fs.Mount` (`defer attachRaw(...)()` runs `attachRaw` at once). `DialRaw` has no other non-test caller. The `/ws` hello carries only the client ID. A `/raw` error is logged, and the mount keeps the envelope | `cmd/fs-relay-bind/main.go:144,159,172`, `cmd/fs-relay/ws.go:49` |
| `splice` on the client (`viaRawPipe`) is the client's own choice, `spliceCeiling()` per platform. It reads plain bytes from the socket | `cmd/fs-relay-bind/route_linux.go`, `route_darwin.go` |
| `splice` on the server is inside the server. The raw frames carry plain bytes either way | `cmd/fs-relay/raw.go` `rawRead`, `spliceIn` |
| `copyfilerange` copies from one server file to another on the server (`copyLoop`). No file data crosses the network | `internal/local/file.go` `copyLoop`, `cmd/fs-relay-bind/node.go:293` |

So the client needs no new capability flag. We own both ends,
so one MAY be added later without a version gate. A Darwin server without
`splice` still serves the same raw frames. If the buffered raw path is
not faster than the envelope on a Mac, the server sends
`Fsr-Raw-Min: 0` and the client turns the raw path off.
<!-- END ap: capabilities -->

## Git Pin Points

- goal created: `ab142c9`
