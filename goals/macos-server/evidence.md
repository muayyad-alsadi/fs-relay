# Evidence: macOS server

Branch `macos-server`, commits `b70c698` to the closure commit. Host:
Linux 7.3.8, 12 CPUs, Go 1.26.0. No Mac was used.

## CI evidence (run on this Linux host)

| # | Criterion | Proof | Result |
|---|-----------|-------|--------|
| A1 | Darwin builds of `fs-relay`, both arches | `just check-darwin` (vet of `./...` for arm64 and amd64) | exit 0 |
| A2 | One errno table for the server and the Mac client | `internal/wire/errno_*.go`; Linux identity test passes; Darwin tests compile | Linux pass; Darwin tests not run |
| A3 | Open flags convert on both ends | `internal/wire/flags_*.go`; Linux test: wire values equal host values | Linux pass; Darwin tests not run |
| A4 | No-replace rename on a Mac server | `TestRenameRules` uses wire flags; `renameAt` Darwin file | Linux pass; Darwin not run |
| A5 | One inode per spelling on APFS | `key_darwin_test.go` | compiled only; not run |
| A6 | The zip holds `fs-relay`; `update` reads it | `darwin_bins`; `update_darwin.go`; `update_darwin_test.go` | `just darwin-slices` not run here; Darwin tests not run |
| A7 | Linux sizes and benchmarks | `just sizes-diff e0c320f`; bench below | pass |
| A8 | `just verify`, `just lint` | run at the closure commit | exit 0, `gating="0"` |
| A9 | Manual Mac checks reported | the "Mac evidence" table below | done (all not run) |

### Linux sizes (`just sizes-diff e0c320f`)

5 of 394 server functions changed; none is on the read, write,
lookup, readdir, or raw path:

| Function | Before | After | Why |
|----------|--------|-------|-----|
| `local.rename.func1` | 901 | 874 | calls `renameAt` |
| `local.renameAt` | - | 156 | new platform function |
| `local.statfs.func1` | 628 | 662 | `fsNames` |
| `main.runSelfUpdate` | 2958 | 3086 | asset per platform |
| `main.writeCall` | 750 | 751 | `ErrnoToWire`: same instruction count, error path only |

### Linux benchmarks (`bench-before.txt`, `bench-after.txt`, 10 runs, median)

`benchstat` is not installed; the medians come from a short script.

| Benchmark | Before ns/op | After ns/op | Delta | Allocs |
|-----------|-------------:|------------:|------:|-------:|
| Lookup | 85810 | 85144 | -0.8% | 153 = 153 |
| ParamsRoundTrip/lookup | 2465 | 2442 | -0.9% | 10 = 10 |
| ParamsRoundTrip/read | 2508 | 2471 | -1.5% | 9 = 9 |
| RawRead | 371963 | 376176 | +1.1% | 20 = 20 |
| Resolve/lookup_x32 | 2177780 | 2205078 | +1.3% | 3233 = 3233 |
| Resolve/resolve | 123556 | 126204 | +2.1% | 97 = 97 |

Run-to-run spread (coefficient of variation) is 1% to 3%, so each
delta is inside the noise.

## Mac evidence (T9)

| Check | Status |
|-------|--------|
| `macos` CI job: `just test-client`, `just test-server`, `just macos-zip` | not run: the branch is not pushed |
| A Linux mount and a Mac mount on a Mac server | not run |
| A Mac mount on a Linux server: `O_APPEND`, `O_TRUNC`, `O_SYNC` opens | not run |
| Create, rename with `NOREPLACE`, `EAGAIN` on a held lock | not run |
| SQLite across two mounts; a large read and write | not run |
| `/raw` against envelope throughput (decides `Fsr-Raw-Min: 0`) | not run |
| `Foo` and `foo` give one file and one inode on default APFS | not run |
