# Limits between the mount and the server

This page lists every size or count limit on traffic between `fs-relay-bind`
and `fs-relay`, and what happens when a call meets it. Each limit is in one of
three groups:

- **Planned.** The client knows the limit before it calls. It splits the work
  into parts that fit, sends one part, then the next. Nothing fails.
- **Refused.** The client sends the call. The other end refuses it with a
  defined error, and the caller handles that error.
- **Undefined.** Nothing plans for the limit and nothing returns a defined
  error. The call fails in a way the caller cannot act on, or the session
  drops.

`ROADMAP.md` has one entry for each limit that should change, under
"Limits to revisit".

## Risk direction

Server responses are not a risk to the mount: the mount trusts its server
(`MaxReply` only stops corrupt lengths). The risk runs the other way: one
server serves many mounts, so client requests and client-driven server work
(memory and open file descriptors) must be bounded ahead of time with
cursors and budgets rather than failing after the fact.

## Undefined

None. L1–L5, L7, L8, L13, and L14 are fixed or planned; see below.

## Refused

The caller gets a defined error. Some of these still need work, because the
rule is not visible to the client ahead of time.

### L6. The request cap on the server

- **Where:** `cmd/fs-relay/serve.go` (`http.MaxBytesReader`),
  `cmd/fs-relay/ws.go` (`SetReadLimit`), and `internal/wire/wire.go`.
- **Value:** `MaxBody`, about 1.06 MB.
- **What happens:** a larger request is refused. The mount never builds one,
  because a write is at most `MaxWrite` (see L9), and `resolve` is at most
  512 KiB.
- **Verdict:** correct. This guard protects the server. Keep it. If a
  request ever needs more room (a large `resolve`), base the cap on that
  request's meaning, not on one global number.

## Planned

The client splits the work ahead of time. Nothing fails.

### L8. Batch of small files (`reads`: `MaxReadBatch` 256, `MaxPrefetch` 64 KiB, `MaxWrite` 1 MiB)

- **Where:** `cmd/fs-relay-bind/prefetch.go`, `internal/local/file.go`, and
  `internal/wire/wire.go`.
- **What happens:** the mount picks regular files of at most 64 KiB and
  closes a batch at 256 files or `MaxWrite` (1 MiB), whichever comes first.
  The server checks the same rules and stops adding blobs at `MaxWrite`.
  Skipped files are read normally later.
- **Verdict:** planned on both ends. Tiny files pack up to 1 MiB per call.

### L9. One write (`MaxWrite`, 1 MiB)

- **Where:** `cmd/fs-relay-bind/main.go` (`opts.MaxWrite`) and
  `cmd/fs-relay-bind/writeback.go`.
- **What happens:** the kernel never sends a FUSE write above `max_write`.
  The write-behind buffer sends when it reaches 1 MiB.
- **Verdict:** a FUSE fact, not arbitrary.

### L10. One read (`Size` ≤ `MaxWrite`)

- **Where:** `internal/local/file.go` (`read`).
- **What happens:** the kernel's read size follows the mount options, which
  stay under 1 MiB, so the mount never sends a larger `Size`. A client that
  sends one directly gets a parameter error, not an errno: HTTP answers 400,
  and the websocket answers with a fault for that call.

### L11. One copy (`MaxCopy`, 1 GiB)

- **Where:** `internal/local/file.go` (`copyfilerange`).
- **What happens:** the server copies at most 1 GiB and returns the count.
  A short count is normal for `copy_file_range(2)`, and the kernel or the
  program calls again for the rest.
- **Verdict:** set by the reply's `uint32` count. Not arbitrary.

### L12. The raw read window and `RawSpare`

- **Where:** `internal/wire/raw.go` (`RawLimits`), `cmd/fs-relay/raw.go`,
  and `cmd/fs-relay-bind/route_linux.go`.
- **What happens:** both ends agree on the window from the pipe sizes they
  can get. The mount sends a read on the raw path only when it fits that
  window.
- **Verdict:** set by kernel pipe sizes. Not arbitrary.

### L13. Namespace length (`MaxNamespace`, 255)

- **Where:** `internal/wire/wire.go` (`CheckNS`), checked by the mount at
  start and by the server on every request.
- **What happens:** the mount refuses a name over 255 bytes before it
  connects, matching the POSIX and APFS filesystem name limit (`NAME_MAX`).
- **Verdict:** planned. Matches the host filesystem limit.

### L14. Mount caches (`maxHeld` 64 MiB, `maxDirs` 8,192, `maxDirEntries` 100,000)

- **Where:** `cmd/fs-relay-bind/cache.go`.
- **What happens:** both the small-file body cache (`maxHeld` 64 MiB) and
  the directory listing cache (`maxDirs` 8,192 and `maxDirEntries` 100,000)
  evict least-recently-used entries when full, keeping the active working
  set warm within a fixed memory budget.
- **Verdict:** planned and bounded.

### L15. Error text kept from a failed reply (512 bytes)

- **Where:** `internal/client/ws.go`, `internal/client/join.go`, and
  `internal/client/raw.go`.
- **What happens:** the mount keeps the first 512 bytes of an error body for
  its message. The status code decides the outcome; the text is only shown.
- **Verdict:** fine.

## Fixed

### L1. The reply cap on the mount

The mount read replies through `MaxBody` (about 1.06 MB), a request guard
used on the wrong side. A loopback mount with 20,000 entries in one
directory confirmed it. Over the websocket, `ls` failed with an I/O error
and the session dropped. Over HTTP POST, the cut reply made the decoder
panic inside the mount.

Now replies have their own bound, `MaxReply` (1 GiB), which only stops a
corrupt length. A cut or corrupt message fails to decode with an error and
never panics, on both ends. The same mount lists all 20,000 entries over
both transports.

### L5. `resolve` limits

There were two rules, and they failed in two ways. Now there is one public
rule: at most 32 steps in all. A step is one component of one path, and a
duplicate path counts again. A client counts it before it sends: the
slashes plus one, summed over the paths. A call within the rule never
reaches the decode bounds (128 entries, 512 KiB), so the session never
drops. A call over the rule gets `EINVAL`.

### L2. Budgeted `readdirs` prefetch batches

The server now enforces a total batch budget (`MaxReaddirsEntries` 2,048 and
`MaxReaddirsBytes` 512 KiB) across each `readdirs` call, passing the
remaining budget directly into `f.Readdir(remaining + 1)`. A child directory
that does not fit completely is aborted in O(remaining) and omitted cleanly
so the mount never caches a partial listing and instead reads it on demand
through paged `readdir`.

### L3. Cursor-paginated `readdir`

`readdir` now paginates with opaque `Cursor` and `Next` tokens using
incremental `f.Readdir(n)` bounded by `MaxDirPage` (2,048 entries) and
`MaxDirPageBytes` (512 KiB). Small and exact-page directories close their fd
immediately and finish in one round trip with `Next == ""` and zero server
cursor state. Multi-page cursors live in a bounded per-tree table (cap
1,024, 30 s idle TTL, isolated by `(namespace, inode, client)`) and close on
the final page, on `releasedir` with `Cursor`, or on client disconnect. The
mount keeps only the current page in `dirHandle` (O(page) memory on both
ends) and skips speculative prefetch on multi-page directories.

### L4. Non-blocking coalescing event queue on the mount

`internal/client` now decouples the websocket and join readers from
`kernel.loop` with a non-blocking coalescing queue (`evictQueue`, cap
4,096). Duplicate `(Parent, Name)` evictions coalesce while queued, and an
overflow above 4,096 collapses pending entries into a single resync. The
websocket reader never blocks on evictions, so call replies cannot stall
behind an eviction burst.

### L7. Lost events on the server (`pubQueue`, 64)

When a mount's queue is full, the server ends its stream. On the websocket,
an eviction that did not fit is dropped, and owed events expire with the
8-second hold. The mount's prefetched small-file bodies and directory
listings have no timeout, so a lost eviction could leave them stale.

Now, after every reconnect, the client hands the mount a resync, and the
mount drops those caches. Kernel names and attributes recover on their own
1-second timeout. The server still drops websocket evictions on a full
queue; the resync makes that safe.

## Outside mount–server traffic

These read input from outside the system and are bounded on purpose: the
token file (4 KiB), the GitHub release metadata (1 MiB on the mount, 2 MiB on
the server), the release download, and `checksums.txt` (64 KiB). They stay.
