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

## Undefined

These need a fix. They are the reason this page exists. L1, L5 and L7 are
fixed; see "Fixed" below.

### L2. The batched listing (`readdirs`) under the reply cap

- **Where:** `cmd/fs-relay-bind/prefetch.go` (`prefetchDirs`, `fetchDirs`)
  and `internal/local/dir.go` (`readdirs`).
- **What happens:** the mount asks for up to 32 child directories in one
  call. It counts directories, not bytes. Since the L1 fix, a large reply no
  longer drops the session, so this is only a memory question now: one batch
  can be as large as 32 full listings.
- **Status:** safe after L1. A byte budget per batch is still open.

### L3. No size bound on a listing the server builds

- **Where:** `internal/local/dir.go` (`listDir`).
- **What happens:** the server reads the whole directory into one reply.
  The mount asks for it, so this is the server's own memory, spent at the
  request of a client. A directory of 10 million entries is a reply of about
  700 MB. There is no paging and no budget.
- **Why it matters:** this is where a real guard belongs, because the server
  serves many mounts. A cap on the mount side (L1) cannot help, because the
  server has already built the reply.

### L4. The event queue on the mount can block the reader

- **Where:** `internal/client/client.go` and `internal/client/ws.go`
  (`evicts: make(chan wire.Change, 32)`); the consumer is `kernel.loop` in
  `cmd/fs-relay-bind/cache.go`.
- **What happens:** when 32 events are waiting, the reader stops until the
  consumer takes one. Over the websocket, the reader also carries call
  replies, so replies wait too. The consumer calls the kernel to drop cached
  entries. If that kernel call waits on a FUSE request, and the request waits
  on a reply behind the blocked reader, the mount stalls.
- **Status:** not seen. The chain is possible from the code; it needs a test
  with a burst of more than 32 changes during busy reads before calling it a
  bug or ruling it out.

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

### L8. Batch of small files (`reads`: `MaxReads` 32, `MaxPrefetch` 64 KiB)

- **Where:** `cmd/fs-relay-bind/prefetch.go` and `internal/local/file.go`.
- **What happens:** the mount picks only files of at most 64 KiB and closes
  a batch at 32 files or at `MaxWrite` bytes, whichever comes first. The
  server checks the same rules. If a file grew since the listing, the server
  stops adding blobs at `MaxWrite`. The missing files are read normally
  later.
- **Open point:** the 32 is a count, not a byte budget. Replacing it with a
  byte budget is tuning, not a fix.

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

### L13. Namespace length (`MaxNamespace`, 64)

- **Where:** `internal/wire/wire.go` (`CheckNS`), checked by the mount at
  start and by the server on every request.
- **What happens:** the mount refuses a long name before it connects, with
  a message.
- **Open point:** the number is a choice. A namespace is a directory name,
  so the file system's name limit (255 bytes) is the real bound.

### L14. Mount caches (`maxHeld` 64 MiB, `maxDirs` 8,192)

- **Where:** `cmd/fs-relay-bind/cache.go`.
- **What happens:** when full, the mount does not keep a new entry. The next
  read of it goes to the server. Nothing fails.
- **Open point:** there is no eviction. The first 8,192 directories stay and
  later ones are never cached until something is dropped. A share of memory,
  or a least-recently-used order, would fit better than a fixed count.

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
