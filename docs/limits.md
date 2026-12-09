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

These need a fix. They are the reason this page exists. L7 is listed here,
after L4, because its lost events were found after the numbering was set.

### L1. The reply cap on the mount

- **Where:** `internal/client/client.go` (`io.LimitReader(resp.Body,
  wire.MaxBody)`) and `internal/client/ws.go` (`conn.SetReadLimit(
  wire.MaxBody)`).
- **Value:** `MaxBody`, which is `MaxWrite` + 64 KiB, about 1.06 MB.
- **Why it is wrong:** `MaxBody` guards the server against a large request.
  The same constant was reused on the mount for replies. The server sends a
  reply, and the mount already trusts that server with all of its files, so
  the cap protects nothing.
- **What happens:**
  - HTTP: the mount reads the first 1.06 MB, then fails to decode the reply.
    The caller gets a generic I/O error, not an errno it can act on.
  - Websocket: the library closes the connection when a message is over the
    read limit. Every call in flight on that session fails. The mount
    reconnects, and the next listing of the same directory drops it again.
- **Who meets it:** a directory listing is one reply. An entry costs about
  68 bytes with a 22-character name (a measurement of encoded listings, not
  a mount run). Past about 15,600 entries, `ls` fails. Longer names lower the
  number.
- **Status:** found in the code and in the library's documented behaviour.
  Not yet run on a mount.

### L2. The batched listing (`readdirs`) under the same cap

- **Where:** `cmd/fs-relay-bind/prefetch.go` (`prefetchDirs`, `fetchDirs`)
  and `internal/local/dir.go` (`readdirs`).
- **What happens:** the mount asks for up to 32 child directories in one
  call. The mount counts directories, not bytes, so 32 directories of about
  500 entries each are already over 1.06 MB. `fetchDirs` ignores the error,
  which is correct for a prefetch. Over the websocket, though, the oversized
  reply closes the session, so a prefetch can break calls that are not
  prefetches.
- **Status:** found in the code. Not yet run.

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

### L7. Pending events on the server (`pubQueue`, 64)

- **Where:** `cmd/fs-relay/hub.go` (`give`, `detach`, `replay`) and, on the
  mount, `cmd/fs-relay-bind/cache.go`.
- **What happens:** when a mount's queue is full, the server ends that
  mount's stream. What happens to the events depends on the transport:
  - Join stream (`-post`): the event that did not fit, and the events still
    queued, are kept as owed.
  - Websocket: a lock release is kept as owed. A cache eviction that did not
    fit is dropped, and events still queued are not moved to owed when the
    socket detaches.
  - On rejoin, the server queues at most 64 owed events. The rest stay owed
    for a later rejoin. Owed events expire with the 8-second hold.
- **Effect of a lost eviction:** the mount does not clear its caches when it
  reconnects. A kernel entry or attribute expires after 1 s. The mount's own
  prefetched small-file bodies and directory listings have no timeout: only
  an eviction or a lock grant drops them. So a lost eviction can leave those
  stale until the next eviction for the same name.
- **Status:** found in the code. Not yet run.

## Refused

The caller gets a defined error. Some of these still need work, because the
rule is not visible to the client ahead of time.

### L5. `resolve` limits

- **Where:** `internal/wire/fb.go` (decode: `MaxPathVector` 128 entries,
  `MaxPathBytes` 512 KiB) and `internal/local/resolve.go` (32 distinct
  prefixes, `MaxReads`).
- **What happens:** the two limits fail in two different ways. The mount in
  this repository does not send `resolve`; it is for path-based clients.
  - More than 128 paths, or more than 512 KiB of them: the request does not
    decode. HTTP answers 400 `bad body`. The websocket closes the session.
  - More than 32 distinct prefixes: the request reaches the handler, which
    returns `EINVAL` as a normal call error.
- **The problem:** there are two rules. Decoding allows 128 paths, so
  duplicates still reach the handler, and the handler allows 32 distinct
  prefixes. The first rule drops a websocket session, and the prefix count
  depends on the paths, so the client cannot plan a split exactly. It must
  guess and retry smaller.
- **Fix to decide:** one public rule the client can count before it sends.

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

## Outside mount–server traffic

These read input from outside the system and are bounded on purpose: the
token file (4 KiB), the GitHub release metadata (1 MiB on the mount, 2 MiB on
the server), the release download, and `checksums.txt` (64 KiB). They stay.
