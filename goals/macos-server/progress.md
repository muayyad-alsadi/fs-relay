# Progress: macOS server

Branch `macos-server`, from `agents-docs-changelog` (`e0c320f`), not from
`main`: the goal files and six earlier commits are only on that branch.
The Go code on both is the same for the server.

## T0 Linux baseline

- `cmd/fs-relay/raw_bench_test.go`: `BenchmarkRawRead`, a `/raw` read
  of one window through `httptest` (commit `b70c698`).
- `just sizes <pattern>`: nm sizes of the server, and the inline
  choices. Pattern in `nm-pattern.txt`.
- `bench-before.txt`: `just bench . "./internal/local ./internal/wire
  ./cmd/fs-relay" 10`.
- `nm-before.txt`: `openFlags` and `errnoCode` are inlined, so their
  callers are recorded: `create.func1`, `open.func1`, `rawStatus`.

## T1 Wire numbers

- `internal/wire/errno_{linux,darwin}.go`: `ErrnoToWire`,
  `ErrnoFromWire`. The client table moved here from
  `cmd/fs-relay-bind/errno_darwin.go`.
- `internal/wire/flags*.go`: wire `Open*` and `Rename*` constants;
  `OpenToWire`, `RenameToWire` (identity on Linux).
- Server: `writeCall`, `wsBody`, `rawReply` call `ErrnoToWire`;
  `openFlags` and `rename` test the wire constants.
- Mac client: `Create`, `Open`, `Rename` convert before they send.
- Darwin tests compile with `GOOS=darwin go vet`; they run in the
  `macos-15` job (T6).
- Sizes: all the same, except `main.writeCall` 750 to 751 bytes. Its
  instruction count without NOPs is the same (146 against 148 lines
  of `objdump`, one register move swapped). It is on the error path,
  after `errors.As`. Not on the read, write, lookup, or readdir path.
<!-- BEGIN T2 -->

## T2 `internal/local` on Darwin

- Platform files: `attr_{linux,darwin}.go` (`fsNames`, `utimeNow`,
  `utimeOmit`, `fdPath`), `dir_{linux,darwin}.go` (`renameAt`,
  `unixStat`), `file_{linux,darwin}.go` (`copyLoop`; splice on Linux;
  `Tree.ReadAt`, `Tree.WriteAt` on Darwin). `pipe.go` is now
  `pipe_linux.go`.
- Darwin `fdPath` uses `fcntl(F_GETPATH)` through `unix.FcntlInt` with
  a heap buffer: `x/sys` has no wrapper. `TestDarwinFdPath` checks it
  on `macos-15`.
- Darwin `copyLoop`: `pread`/`pwrite`, 1 MiB buffer.
- Splice tests moved to `splice_linux_test.go`. Rename tests use the
  wire constants.
- `GOOS=darwin go vet ./internal/local` passes for arm64 and amd64.
  Linux sizes: the same as after T1.
<!-- END T2 -->
