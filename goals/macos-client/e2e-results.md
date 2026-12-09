## Linux e2e non-regression: main vs feat/macos-client

Commits: main 147f7a6, feat/macos-client 76cb034
Machine: 12 CPUs, kernel 7.3.8-300.fc45.x86_64, 13th Gen Intel(R) Core(TM) i7-1365U

### Method
Both pairs built with CGO_ENABLED=0 -trimpath -s -w. Server on 127.0.0.1 (free port), token file, shared data dir created once (1 GiB file, 5000 files of 1-8 KiB in 50 dirs, 2000 files 4 levels deep). Each measurement uses a fresh server+mount (unmount with fusermount3 -u, restart); order A B A B, 7 runs each; wall time via bash EPOCHREALTIME (hyperfine not installed). Median, min and max-min spread reported.

| Workload | main med | main min | branch med | branch min | diff med | spread main/branch (max-min) |
|---|---|---|---|---|---|---|
| seq read 1GiB | 4.98s | 4.75 | 4.82s | 4.55 | -3.2% | 0.69 / 0.99 |
| write 256MiB fsync | 2.50s | 2.28 | 2.38s | 2.31 | -4.6% | 0.44 / 0.39 |
| find+cat 5000 files | 2.35s | 2.11 | 2.44s | 2.12 | +4.1% | 0.50 / 0.48 |
| stat 2000 deep | 2.00s | 1.68 | 1.86s | 1.73 | -7.2% | 0.45 / 0.70 |

### Caveats
- Single host, loopback only. No root, so page cache not dropped: restart is the cold step and the server-side page cache stays warm (reads hit RAM).
- Write run includes conv=fsync; write time depends on disk state. Stat/find workloads are dominated by per-call round trips.
