# fs-relay — design contract

`README.md` says what fs-relay is. This file is the contract: how the wire, the inodes and the locks behave. `ROADMAP.md` tracks progress. `AGENTS.md` says how the code is written.

## Problem

A directory on one host should be usable as a filesystem on another, over plain HTTP, without a kernel network-filesystem stack. The wire must carry binary file bytes, and each call must map onto a FUSE method with minimal translation, so that relaying stays cheap to write and cheap to reason about.

## Shape

Two processes:

- `fs-relay` is an HTTP server. It applies one filesystem call to the directory `data/<namespace>/`.
- `fs-relay-bind` is a FUSE3 mount (`github.com/hanwen/go-fuse/v2`, as in kvfs). It is one of the two clients below.

A third connection, described under Large transfers, carries only large reads and writes. Metadata stays on the websocket or on POST.

The path segment after `/fs/` is the namespace: `[A-Za-z0-9_-]+`, non-empty, at most 255 bytes (matching POSIX and APFS `NAME_MAX`). It selects the directory under `data/` and nothing else. There is no shard level, because there is one directory tree. Anything outside the grammar is refused before any file is touched.

## Command line

`fs-relay -version` prints the binary name, the build version and the revision when known, then exits 0. `-h` prints the purpose, usage, example, version and flags to stdout, then exits 0. Any unexpected positional argument to `fs-relay` prints `unknown argument "<arg>"` and the usage to stderr, then exits 2. A flag after the mountpoint prints `flags must come before the mountpoint: <flag>` and the usage to stderr, then exits 2. `fs-relay-bind` follows the same rules.

## Token

Every connection except `GET /` and the admin page carries one shared secret. The header is `Authorization: Bearer <token>`. The secret is at least 8 characters from `[A-Za-z0-9_-]`. Capitals are distinct. That alphabet needs no encoding in a header or a URL. The server does not write the secret into a response, a client id, or a URL. The admin page has its own secret; see "Admin page".

Omit `-token` and `-token-file` and the server prints a secret on its standard error, then uses it. Pass `-token` and that value is the secret when it meets the rule. A value that is too short, or that uses another character, stops the process before it listens. `fs-relay-bind` takes the same flags and sends the secret. It does not invent one. An empty pair on the mount stops it with `pass -token or -token-file`.

`-token-file <path>` reads the secret from a regular file. The process stops if the file is missing, is not a regular file, is larger than 4 KiB, is empty, or has any group or other permission bit. The server also refuses a file that belongs to a user other than root or itself. The permission rule is the point: an argv secret is readable in `ps`, while a mode-600 file is not. `-token` and `-token-file` cannot be combined, and an explicitly empty value for either flag is refused.

A request with no secret is `401` and `{"error":{"code":401,"message":"missing token"}}`. A secret that is not the server's is `401` and `{"error":{"code":401,"message":"wrong token"}}`. The server writes the client's address and that reason to its standard error. A bad client id is `400`, and that refusal is logged with the address too. The mount does not retry a refused token. It stops and says so. A server that was restarted without `-token` printed a new secret. `GET /` stays open: it is the welcome page and the health check.

The server names a mount with a UUIDv7 and returns `<uuid>.<signature>`. The signature is HMAC-SHA256 of the uuid, keyed by the secret, written with the URL-safe base64 alphabet and no padding. A `join` that presents an id must present that whole string. The server signs the uuid again and accepts the id only when the signature matches. Anything else is `400`. A websocket mount is named the same way. The mount keeps the id and sends it back when it joins again.

## Clients

A namespace is an existing directory under the data root. The server creates the data root at startup, locks it against a second fs-relay process unless `-force-multi-serve` is passed, and never creates a namespace. A `join` for a missing namespace is HTTP 404, and the mount stops.

A mount is one of two clients. Both speak the same envelope. They differ in how calls and events travel. Before dialing, `fs-relay-bind` requires a single non-empty mountpoint argument that names an existing directory (empty unless `-force-existing-mnt` is passed). The mount defaults to the websocket. `-post` selects the other. `-ws` is the same as the default. Passing both flags is an error.

**Websocket.** One `GET /ws/<namespace>` stays open. The socket is bidirectional. Every call and every event is one binary message on it. There is no second stream, and there is no `Transfer-Encoding` header. The websocket frame is the framing, so an event has no length prefix. The server's first message carries the client id and no call id.

```mermaid
sequenceDiagram
    participant Mount
    participant Server
    Mount->>Server: GET /ws/namespace
    Note over Mount,Server: one socket, both directions
    Mount->>Server: call
    Server-->>Mount: result for that call
    Server-->>Mount: event
```

**POST.** `-post` uses two directions on purpose.

- Client to server: each call is its own `POST /fs/<namespace>`. The response to that POST is the result of that call, one envelope, with a `Content-Length`. A POST has no request id. The HTTP exchange is the correlation.
- Server to client: at start the client sends `POST /fs/<namespace>` with method `join`. This is not a filesystem call. The response stays open for the life of the mount. Its headers are `Content-Type: application/x-flatbuffers` and `Transfer-Encoding: chunked`. The server does not write that transfer header itself: it sets no `Content-Length` and flushes after every event, and the HTTP server adds `Transfer-Encoding: chunked`. The body is one way, server to client. Each event is one chunk holding a little-endian uint32 length and then one envelope, not a text line. A length above the body limit closes the stream. The body limit (1 MiB plus 64 KiB) guards requests and join events. A reply to a call has its own bound of 1 GiB, which the mount enforces: the mount trusts its server, so this bound only stops a corrupt length. A listing of ten million names fits. A reply or request that is cut or corrupt fails to decode with an error; it never crashes the reader. The first event carries the signed client id. Later events are evictions or a lock release.

Calls never travel on the chunked response, and events never travel as the response of a filesystem POST.

```mermaid
sequenceDiagram
    participant Mount
    participant Server
    Mount->>Server: POST /fs/namespace join
    Note over Server,Mount: response stays open, Transfer-Encoding chunked
    Server-->>Mount: chunk, signed client id
    Mount->>Server: POST /fs/namespace call
    Server-->>Mount: result of that POST
    Server-->>Mount: chunk, event
```

## Large transfers

A read or write at or above a threshold moves its file bytes on a separate TCP connection, so the kernel can splice them. The mount keeps up to eight of these connections. Each one handles one transfer at a time.

The threshold is computed once, when the server starts, from the data directory:

```
Min = clamp(32 × st_blksize, 64 KiB, Max)
Max = min(1 MiB, the pipe size the kernel grants), minus 64 KiB when that still leaves at least 64 KiB
```

`st_blksize` comes from `stat` of the data directory. The server sends `Min` and `Max` on the handshake. The mount uses the raw path when the byte count is inside that window. Anything smaller, or a server that does not offer the path, stays on the FlatBuffers envelope. `-raw=false` on the mount does not dial it.

```mermaid
sequenceDiagram
    participant Mount
    participant Server
    Mount->>Server: GET /raw/ns, Upgrade fs-relay-raw/1
    Server-->>Mount: 101, Fsr-Raw-Min, Fsr-Raw-Max
    Note over Mount,Server: plain TCP from here, one transfer at a time
    Mount->>Server: read header, 40 bytes
    Server->>Server: splice file to pipe
    Server-->>Mount: reply header, 16 bytes, then splice pipe to socket
    Mount->>Mount: splice socket to pipe, then pipe to /dev/fuse
    Mount->>Server: write header, 40 bytes, plus the bytes
    Server->>Server: splice socket to pipe, then pipe to file at offset
    Server-->>Mount: reply header, written count
```

Handshake, written by the mount on a new TCP connection:

```
GET /raw/<namespace> HTTP/1.1
Host: <host>
Authorization: Bearer <token>
Fsr-Client: <signed-client-id>
Connection: Upgrade
Upgrade: fs-relay-raw/1
```

`Fsr-Client` is optional against a single server and required against a multi-backend `fs-relay router` so the router pairs the raw socket with the backend that owns the mount's handles.

The server checks the namespace, hijacks, and refuses the connection if any body bytes were already buffered. It answers:

```
HTTP/1.1 101 Switching Protocols
Connection: Upgrade
Upgrade: fs-relay-raw/1
Fsr-Raw-Min: <min>
Fsr-Raw-Max: <max>
```

After that the socket is not HTTP. A missing `Upgrade` header is HTTP 400.

Request header, 40 bytes, little-endian:

| Offset | Type | Field |
|---|---|---|
| 0 | 4 bytes | magic `FSRQ` |
| 4 | u16 | op: 1 read, 2 write |
| 6 | u16 | reserved, 0 |
| 8 | u64 | inode, for a read without a handle |
| 16 | u64 | fh, always for a write, and for a read when set |
| 24 | i64 | offset |
| 32 | u32 | length, at most Max |
| 36 | u32 | reserved, 0 |

A write request is that header plus exactly `length` file bytes.

Reply header, 16 bytes, little-endian:

| Offset | Type | Field |
|---|---|---|
| 0 | 4 bytes | magic `FSRP` |
| 4 | u32 | errno, 0 on success |
| 8 | u32 | length: bytes that follow for a read, bytes written for a write |
| 12 | u32 | reserved, 0 |

A successful read is followed by exactly `length` bytes. An errno reply has length 0 and no body. A bad magic, an unknown op, a nonzero reserved field, a length of 0, or a length above Max closes the connection. A filesystem error does not.

The server moves a read into a pipe before it writes the reply, so a short read at end of file is the length in the header. It then splices that pipe to the socket. A write is spliced from the socket into a pipe and from the pipe into the file at `offset`. A host filesystem that refuses the splice into the file is copied from the pipe instead. A write publishes the same eviction as `write`, also when it fails: a failed write may have stored some bytes.

The mount splices a read reply into a pipe and hands that pipe to FUSE, which splices it on into `/dev/fuse`, when the pipe can hold the reply. Otherwise it reads the reply into the FUSE buffer. A write the mount sends is one `writev` of the header and the bytes FUSE already delivered. A transport error is retried once on the envelope. A read or write at an offset is safe to repeat.

```mermaid
flowchart TD
    start["read or write of n bytes"] --> rawOn{"raw dialed?"}
    rawOn -->|no| env[envelope call]
    rawOn -->|yes| win{"Min <= n <= Max?"}
    win -->|no| env
    win -->|yes| kind{write?}
    kind -->|yes| rw["raw write"]
    kind -->|no| fits{"n fits in a pipe?"}
    fits -->|yes| rp["raw read into a pipe"]
    fits -->|no| rb["raw read into the buffer"]
```

## HTTP Range access

`GET /http/<namespace>/<path...>` (and `HEAD` on the same route) serves regular files inside `data/<namespace>/` over plain HTTP with Bearer token authentication (`Authorization: Bearer <token>`). Methods other than `GET` and `HEAD` return HTTP 405.

- Confinement: `internal/local` validates the namespace, rejects empty or climbing paths, opens the file through an OS root handle (`os.OpenRoot`) with `O_NONBLOCK`, and requires a regular file. Relative symlinks inside `data/<namespace>/` are followed; symlinks or paths that escape the namespace, or non-regular files such as FIFOs, return HTTP 400. A directory target, missing file, or missing namespace returns HTTP 404. Permission errors return HTTP 403.
- Headers and streaming: responses set a strong `ETag` from device, inode, size, modification time, and status-change time (`ctime`), `Cache-Control: private, no-cache`, and `Content-Type` (falling back to `application/octet-stream` when the extension is unknown so `.parquet` skips 512-byte content sniffing). `http.ServeContent` handles `Accept-Ranges: bytes`, single and multi-range `206 Partial Content`, `416 Range Not Satisfiable`, `If-None-Match` (`304`), and `If-Range` on the unwrapped response writer (`sendfile(2)` on Linux).

## Admin page

`GET /ui/` is a page for a person: connected mounts, namespaces, and files. The page, its script, and its style are public and hold no data. The calls behind it are under `/ui/api/`. The router does not serve it. `-no-ui` turns it off, and `/ui/` is then 404.

The page has its own secret, the admin token. `-admin-token` and `-admin-token-file` follow the rules of `-token` and `-token-file`. Without them the server makes one and prints it on its standard error as `fs-relay: admin token <value>`. The two secrets must differ. The admin token does not open `/fs`, `/ws`, `/raw`, or `/http`, and the mount token does not open the page. `-no-ui` with an admin token flag stops the process.

| Route | Result |
|---|---|
| `POST /ui/login`, body `{"token":"..."}` | 204 and the session cookie, or 401; 408 when the body takes more than 10 s |
| `POST /ui/logout` | 204; the browser drops the cookie |
| `GET /ui/api/namespaces` | each namespace with its connected mounts |
| `GET /ui/api/list?ns=&dir=&after=` | one page of a directory, at most 1,000 names |
| `GET /ui/api/file?ns=&path=` | the file as an attachment, with the ranges of `/http/`; `HEAD` works too. As with `/http/`, a symlink that stays inside the namespace is followed. `dir` and `name` can take the place of `path` |
| `PUT /ui/api/file?ns=&dir=&name=&replace=` | 201 when the body is stored under that name |

- Session: a call under `/ui/api/` needs the session cookie, or the admin token in the `Authorization` header; without one it is 401. The cookie is `<expiry>.<signature>`. The expiry is Unix seconds, 12 hours after sign-in. The signature is HMAC-SHA256 of `ui-session:<expiry>`, keyed by the admin token, so a mount's signature is never a session. The server keeps no session. A sign-out clears the cookie in that browser only. A new admin token ends every session, so a server that makes one at each start signs everyone out at a restart.
- Cookie scope: `HttpOnly`, `SameSite=Strict`, `Path=/ui`, and `Secure` when the request came over TLS or has `X-Forwarded-Proto: https`. It does not open `/fs`, `/ws`, `/raw`, or `/http`.
- Other sites: a `POST` or `PUT` that a browser sends from another origin is 403. A proxy in front must keep the `Host` header. A proxy that ends TLS must also send `X-Forwarded-Proto: https`, or the cookie has no `Secure`.
- Mounts: a mount is shown by its uuid and its transport, `ws` or `join`. The signature is never sent, because uuid and signature together are the mount's identity. A mount in its 8 s hold is not listed.
- Namespaces: the directories under the data root whose name fits the namespace grammar. A link is not one.
- Listing: sorted by name in byte order. `next` links to the following page and is absent at the end. A name that is added or removed between two pages does not shift the others. The server keeps no cursor, and browsing assigns no inode. A symlink is listed, but the page has no link that opens it. A `dir` with a symlink, `.`, `..`, or an empty name in it is refused.
- Links: the server writes each link, because a name that is not UTF-8 does not survive JSON.
- Upload: the bytes go to a new file `.fs-relay-upload-<random>` in the target directory. When all bytes are stored and synced, the file takes its name in one rename. A reader sees the old file or the new file, never a part. A failed upload leaves the old file as it was. A mount can see the temporary file during the upload. When the upload ends, that name loses its inode and mounts drop it. A server crash, or a directory that became read-only, can leave the file behind. The server logs the second case. A normal stop ends the open uploads with 503 and removes their files. The file is safe to delete then.
- Upload conflicts: a name that exists is 409. `replace=1` replaces a file, or a symlink itself and not its target. A directory is always 409. A directory that was moved or removed during the upload is 409. A new file has mode 0644 less the umask. A replaced file keeps the permission bits that it has when the new file takes its name, whatever the umask is. As with `rename`, the replaced file's inode is dropped.
- Upload and mounts: the upload publishes one eviction with the parent inode and the name. The upload gives its directory an inode, so that it can follow a rename. A mount that does not know that inode ignores the eviction.

## Envelope

FlatBuffers is the only filesystem wire. The content type is `application/x-flatbuffers`. The file identifier is `FSR1`. The schema is `internal/wire/fsrelay.fbs`. One buffer is one envelope.

- `POST /fs/<namespace>`. The body is one buffer.
- `params.namespace` must equal the URL segment.
- Success: HTTP 200 and a result.
- A filesystem failure: HTTP 200 and an error whose `code` is a Linux errno.
- HTTP 400: bad body, unknown method, namespace mismatch, params that do not match the method.
- HTTP 500: a fault that is not an errno.
- No request id on a POST. The HTTP exchange is the correlation.
- File bytes are a byte vector. One call carries at most 1 MiB, which is also the mount's maximum write. The mount may hold several kernel writes and send them together.

`GET /ws/<namespace>` is the same envelope, one binary websocket message per call. The client sets `id` (a nonzero integer) on the request and the server copies it onto every message for that call. Calls overlap. A filesystem failure carries that `id` and the error. A fault that is not an errno carries that `id` and a fault string, and the socket stays up. A body that is not a call, an `id` of 0, a repeated `id`, or a namespace that does not match the URL closes the socket.

`setlkw` is an ordinary call and returns at once. A conflict is `EAGAIN`. The mount waits on its one event stream, then calls `setlkw` again. The server sends a release event only when a mount is waiting. A dropped stream cannot lose the wait: the release is replayed after a rejoin, and a one-second retry bounds anything missed.

`namespace` is required and must match the URL. The other fields are the kernel arguments the method needs: `inode`, `inodes`, `name`, `new_inode`, `new_name`, `fh`, `mode`, `flags`, `offset`, `size`, `data`, `target`, `valid`, `atime`, `mtime`, `uid`, `gid`, `mask`. `inodes` is the list for `reads` and `readdirs`. `valid` uses the Linux FUSE `FATTR_*` bits. `flags` on `open` and `create` use the Linux `O_*` values, and on `rename` the Linux `RENAME_*` values, on every platform. A Mac mount converts its own numbers before it sends. An errno with no Linux number becomes `EIO`. Empty strings and empty byte vectors are absent. A numeric zero is present. `valid` still says which setattr fields count, so a size or owner of zero is applied. A missing required field is HTTP 400. A name of `.`, `..`, or one that contains `/` or NUL is `EINVAL`.

Under `FSR1`, field identity is declaration order. A table only grows by a field appended at the end. Reordering, inserting, deleting, or changing a type needs a new file identifier.

## Inodes and handles

- Root is inode `1` in every namespace.
- The server keeps a process-local map between paths and inodes. The host `st_ino` is not the protocol inode: the namespace directory is not inode 1, and a copy would change it.
- Any other inode is assigned on first `lookup`, `readdir`, `create`, `mkdir` or `symlink` and returned in the result. `readdir` assigns one so a directory entry never carries inode 0. It survives a rename inside the process.
- `create` and a writable `open` return an `fh`. `write`, `fsync`, `release`, `lseek` and the lock calls name that `fh`. A read-only `read` names the inode instead.
- The server opens host files without `O_APPEND`. The kernel resolves the append offset and sends it with the write.
- The map and the open files die with the process. A transport error or a restart means the client must remount.
- `..` and absolute paths never leave `data/<namespace>/`. A name containing `/` or equal to `.` or `..` is refused with `EINVAL`.

## Methods

Names are the go-fuse methods, lowercased. Arguments are the kernel's, plus `namespace` and, where a call is about a name, the parent `inode`. The signatures mirror FUSE so that a relay is a thin translation.

M1 surface, which is also what `tar` needs: `lookup`, `getattr`, `setattr`, `access`, `statfs`, `mkdir`, `create`, `open`, `read`, `reads`, `readdirs`, `write`, `flush`, `fsync`, `release`, `opendir`, `readdir`, `releasedir`, `unlink`, `rmdir`, `rename`, `symlink`, `readlink`. `reads` returns the whole body of each named inode that is a regular file of at most 64 KiB, at most 256 inodes and 1 MiB of bytes. A larger file, an empty file, or a missing inode is omitted from that result. `readdirs` lists up to 32 child directories within one batch budget (2,048 entries and 512 KiB). A missing inode, a non-directory, or a directory that exceeds the remaining budget is omitted cleanly so no partial listing is returned. `readdir` stats each child once and paginates large directories with opaque `cursor` and `next` fields (at most 2,048 entries or 512 KiB per page). A directory that fits in one page returns an empty `next` and holds no server cursor. Multi-page cursors are bound to `(namespace, inode, client)`, capped per server with an idle TTL (30 s), and closed on the final page, on `releasedir` with `cursor`, or on client disconnect; an expired cursor returns `ESTALE` and a malformed or mismatched cursor returns `EINVAL`.

`copyfilerange` copies up to `size` bytes from `fh` or, when `fh` is absent, from `inode`, at `offset`, into `fh_out` at `offset_out`. `fh_out` and `offset_out` are appended fields of `params`. A `flags` value other than zero is `EINVAL`. The server calls `copy_file_range(2)` and returns a short count as success. The destination name is evicted. Overlapping ranges of one file are `EINVAL`, as `copy_file_range(2)` gives on Linux.

`rename` follows `rename(2)`: a file replaces a file, a directory replaces an empty directory, and the other pairings fail with `EISDIR`, `ENOTDIR` or `ENOTEMPTY`. `RENAME_NOREPLACE` is honored. `RENAME_EXCHANGE` and `RENAME_WHITEOUT` fail with `EINVAL`.

`resolve` is for path-based clients, such as the libfuse 2 high-level API, older Python bindings like fusepy, and FSKit. `fs-relay-bind` is inode-based and does not send it. The call carries `paths`, relative to the namespace root, and `with_parents`. It turns up to 32 path steps into inodes in one call, where a path-based client would otherwise send one `lookup` per component.

- Validation. The call has at least one path and at most 32 steps. A step is one component of one path, so a client counts the slashes plus one for each path and adds them up. A duplicate path counts again, and a prefix that two paths share counts once for each path. A path has no leading or trailing slash, no empty, `.` or `..` component, and no NUL. Any invalid path, or more than 32 steps, fails the whole call with `EINVAL`. A call within this rule always decodes. The decoder also refuses more than 128 entries in `paths` or more than 512 KiB of path bytes, as a malformed request (HTTP 400 on a POST; on the websocket the server closes the session). A client that follows the step rule never reaches those bounds.
- Walk. The server sorts the paths in byte order and visits each distinct prefix once, shortest first, with one `lstat`. A symlink is never followed, so a path below one is treated as missing. The walk stops at the first missing prefix of a path.
- Result. `paths` and `inodes` are parallel and sorted in byte order. They list each requested path that exists. With `with_parents` they also list every existing ancestor. Each inode is the one `lookup` returns for that name. `not_found` lists the shortest missing prefix of each path that has one. A missing path is not an error. No attributes are returned; the caller uses `getattr` with the inode.

`getlk`, `setlk` and `setlkw` carry `owner`, `lock`, `offset`, `size`, `pid` and, for `flock`, the flag bit. `lock` is `F_RDLCK`, `F_WRLCK` or `F_UNLCK`. `offset` is the first byte and `size` the length; a size of all ones means to the end of the file. `getlk` returns a `lock` table with type, start, end and pid, or `F_UNLCK` when the range is clear.

## Coherence

Attribute and entry timeouts are 1s. The negative timeout is 500ms. A read-only open keeps the kernel page cache (`FOPEN_KEEP_CACHE`). A create, and any writable open, bypasses it (`FOPEN_DIRECT_IO`).

A write is acknowledged by the mount and sent when contiguous bytes reach 1 MiB, when a write is not contiguous, or on `fsync`, `release`, an unlock (`setlk` or `setlkw` with `F_UNLCK`), a read, a setattr or a `copyfilerange` of that file. `flush` reports an earlier send error and does not itself send. `release` sends any bytes still held and closes the server handle in that one call. A `close` of one descriptor, while another descriptor of the same file remains, leaves those bytes on the mount until the last `release`, or until one of the sends above. Other mounts see the bytes once they are sent. A failed send is reported by the next write, and by `close` or `fsync`.

A read-only open does not take a server file handle. `read` names the inode, and that open's `flush` and `release` stay on the mount. `fsync` sends bytes the mount is holding and then syncs. `readdir` carries each name's attributes. The mount answers the lookup and getattr that follow from those, until an eviction drops them. Opening a directory does not take a server handle either.

After a single-page listing, the mount calls `reads` for the regular files in it that are at most 64 KiB. One call carries at most 256 names and 1 MiB of bytes. A larger file stays a normal `read`. The mount keeps those bodies until an eviction for that name or a resync, evicting least-recently-used entries once 64 MiB is held. A read the cache cannot answer uses `read`. The same listing's child directories are fetched with `readdirs`, at most 32 per call within the server batch budget, and a later `readdir` of one of those directories is answered from that until an eviction or a resync drops it. The mount keeps at most 8,192 listings and 100,000 total entries, evicting least-recently-used listings when full. Multi-page directories skip speculative prefetch and keep only the current page in memory on the mount.

A mount is one subscriber for its namespace. There is no per-file socket and no per-lock socket. On `SIGINT` or `SIGTERM`, `fs-relay-bind` unmounts cleanly within 2s, or detaches lazily (`fusermount3 -uz` / `MNT_DETACH`) and exits non-zero when open files or a stalled flush keep the mount busy.

- The server writes a heartbeat on the chunked `join` response every 2s. A mount that receives nothing for 6s treats the stream as stalled and joins again. The first try of an outage runs at once. Each try after that waits 100ms. A session that stays up for 1s clears that wait. The server keeps that mount's undelivered cache evictions and lock wake-ups for 8s, then discards them. A rejoin inside the window receives them. Events can still be lost: a websocket eviction that did not fit a full queue is dropped, and owed events expire with the hold. So after every reconnect the client hands the mount one resync (a change with parent inode 0, which no inode has), and the mount drops all its saved small-file bodies, directory listings, and remembered attributes. A body or listing fetched before the resync is not saved when it arrives. Kernel names recover on their own 1s timeout. A signed id the server has not seen is a new mount. An id whose signature does not match the token is refused. Inodes still die with the server process.
- A websocket client does not call `join`. The same events are envelopes on the call socket, with no call id. The websocket frame is the framing, so those events have no length prefix. The server sends a ping every 2s and the mount answers with a pong. The mount also sees the same 2s heartbeat. Six seconds of silence, or a dropped socket, fails the calls in flight and dials again. The mount stays up. The retry wait is the same as for `-post`.

The server sends an eviction after a successful `create`, `mkdir`, `symlink`, `write`, `setattr`, `unlink`, or `rmdir`, after a `release` that carried file bytes, and after a rename it sends the old name and then the new name. A refused call sends nothing, except a `write`: it may have stored some bytes, so it is evicted too. The mount reads those events on a background loop, never on a FUSE handler, and calls `NotifyEntry` and `NotifyContent`. A name this mount itself just created, wrote, or changed is left in place: the saved file body is dropped and page cache is invalidated, and the directory listing is dropped, but the name stays so the next lookup is local. Another mount still drops the name. A missed eviction leaves cached file bytes stale until the kernel drops the pages. Names and attributes recover within the 1s timeout.

## Locks

Built. The server's table is the authority for POSIX byte-range locks.

- `getlk`, `setlk` and `setlkw` name the inode and, where there is one, the `fh`. `owner` is the lock owner the kernel sent for that open. A holder is keyed by the mount's client id and that owner. Classic POSIX locks are per process, so two opens of one process share an owner; two mounts never do.
- The kernel keeps its own lock table only while the mount does not advertise `FUSE_POSIX_LOCKS`. `fs-relay-bind` sets `EnableLocks`, so every lock call reaches the server.
- `setlk` and `setlkw` both try once and return `EAGAIN` on a conflict. A conflicting `setlkw` records the waiter under the same lock-table mutex before returning `EAGAIN`, and clears that waiter when its owner acquires or unlocks the lock, or when its handle or client closes. The mount waits on its one event stream and calls `setlkw` again. An unlock or a write-to-read downgrade in the namespace wakes waiting mounts.
- A release is one event on the namespace pubsub whose `release` field is the event id, sent only when a mount is waiting on an inode in that namespace. A commit that nobody waits on sends nothing. The event is replayed to a client that rejoins, so a dropped stream cannot leave a wait stuck.
- A release closes the mount's wake-up channel and installs a new one. Every waiter wakes, and the socket or join reader never blocks.
- FUSE does not carry the lock owner on release, so a close drops the locks taken through that handle. A second open that never locked cannot drop the process's locks; those stay until the locking handle closes or the mount dies. A read-only close releases its tracked owners even when it returns a sticky writeback error.
- A close waits for the lock grants already in flight, then releases them with the handle. A grant that starts after the close is refused with `EINTR` and never reaches the server. Without that, a close racing a grant would leave a lock with no holder.
- A `release` names either the `fh` or the `owner`. With an `fh`, it drops every lock that handle's owners hold on that inode. With an `owner` and no `fh`, it drops that owner's locks. A read-only open takes no server handle; its handle remembers the owners that locked through it, so closing it cannot drop another process's locks on the same mount.
- `getlk` reports the first conflicting lock, or `F_UNLCK` when the range is clear. It never blocks.
- Before sending an unlock (`setlk` or `setlkw` with `F_UNLCK`), the mount drains any buffered writes for that inode; if draining fails, the unlock is still sent and the drain error is returned when the unlock succeeds. A lock grant drops the cached attributes and any prefetched file body for that inode.
- The hot path is the three ranges SQLite locks: the pending byte at `0x40000000`, the reserved byte after it, and the 510-byte shared range after that. A new reader read-locks the pending byte, then the shared range, then unlocks the pending byte. Exclusive is a write lock on the shared range and upgrades the same owner's own read lock there. It does not wait for that owner's pending or reserved lock to clear. Any other byte range conflicts by overlap.
- A partial unlock of one of those three ranges splits the remaining bytes onto the overflow list, so the counts stay exact.
- `flock` uses the same record as a whole-file entry. It conflicts with other `flock` locks and never with a byte-range lock.
- The server is the only writer under `data/`. A process that opens those files directly is outside the lock table.

This is what SQLite's rollback journal needs (SHARED, RESERVED and EXCLUSIVE byte ranges). WAL needs shared memory between processes and is not a goal.

## macOS client

`fs-relay-bind` runs on macOS through the macFUSE kernel extension. The server also runs on macOS; see "macOS server". `docs/howto-macos.md` is the install guide.

- Locks. On macFUSE 5.5.0 or newer, `fcntl` and `flock` locks reach the server and are shared with every other mount of the namespace, as on Linux. Before that, or when the kernel offers no lock capability, a lock is held by that Mac only, and the mount prints one warning at start. macFUSE 5.5.0 negotiates POSIX (`fcntl`) and BSD (`flock`) locks separately. If only one family is enabled, requests for the other return `ENOTSUP` on the Mac and never reach the server, and no warning is printed, because the mount warns only when neither is offered. Timed locks and PID-filtered lock queries are not supported.
- Coherence. If the cache notification does nothing on this bridge, a change from another mount shows within the 1s attribute and entry timeout.
- Finder files. The mount passes `noappledouble`. `._*` and `.DS_Store` files are refused and never reach the server.
- `statfs` is answered on the Mac from a 1s cache.
- Large reads use one buffer copy, since macOS has no `splice(2)`. Extended attributes are off, as on Linux.

## macOS server

`fs-relay` runs on macOS with no macFUSE. The wire is the same as on Linux.

- Numbers. errno, open flags, and rename flags travel as the Linux values. The Mac server converts at its edge; an errno with no Linux number becomes `EIO`. `RENAME_NOREPLACE` is `renamex_np(RENAME_EXCL)`.
- Raw connection. macOS has no `splice(2)`. A raw read is one buffered read and one send of the reply header and the data. A raw write reads the data into a buffer, then writes it. The window is the same as on Linux.
- `copyfilerange` is a `pread`/`pwrite` loop on the server, so the data stays off the network.
- Names. An APFS or HFS+ volume finds one file by many spellings: letter case, and the NFC and NFD forms. The inode map keys on the name the volume stores, from `fcntl(F_GETPATH)`, so each file has one inode. A file with more than one hard link keeps the name in the request, so locks taken through two spellings of it do not conflict. The new name of a rename is used as sent, so a case-only rename works.
- `setattr` on an open handle finds the path with `F_GETPATH`, since there is no `/proc`.
- `update` installs from `fs-relay-macos-universal.zip`, and replaces `fs-relay-bind` too when it is in the same folder.

## Router (phase 1)

`fs-relay router` is a stateless read-only reverse proxy inside `cmd/fs-relay`. It accepts `-listen`, repeatable `-backend`, `-token`/`-token-file`, optional `-backend-token`/`-backend-token-file`, `-health-cooldown` (default `5s`), `-backend-timeout` (default `10s`), and `-half-flow-ttl` (default `5s`).

- `GET /{$}` and `GET /healthz` (`200` when at least one backend is healthy, `503` when all are in cooldown) are unauthenticated. All other routes enforce `Authorization: Bearer` with the client token and rewrite upstream requests with the backend token.
- `GET`/`HEAD /http/{ns}/{path...}` distributes per request across healthy backends and retries on transport error before headers are written. Non-GET/HEAD requests receive `405`.
- `POST /fs/{ns}`, `GET /ws/{ns}`, and `GET /raw/{ns}` enforce a default-deny read-only allowlist. Denied calls (including write-flag `open` checked via Linux `wire.Open*` bits, `access` with `W_OK`, `fsync`, unknown methods, and raw writes) return wire `EROFS` without forwarding. Rejected raw writes drain their payload bytes so the socket stays framed.
- Routing follows [`docs/routing-affinity.md`](docs/routing-affinity.md): no long-lived IP or session stickiness. New `/ws/{ns}` and `join` flows balance across healthy backends, open a short-window half-flow slot bounded by a fixed per-client budget (`429 Too Many Requests` when exceeded), and pair `/raw/{ns}` via the server-signed `Fsr-Client` header (`501` if omitted on multi-backend, `400` if forged, `409` if expired).

## Packages

- `cmd/fs-relay`: flags, `router`/`update`/`version`/`help` subcommands and `-update`, 12-hour cached release check in the background on startup and synchronously on `version`/`-version` (development builds and `FS_RELAY_NO_UPDATE_CHECK` skip it), HTTP decode and encode, the raw connection, calls `internal/local`.
- `cmd/fs-relay-bind`: flags, `update`/`version`/`help` subcommands and `-update` (`version` prints its build; `update` delegates to a co-located `fs-relay` or updates `fs-relay-bind` directly), FUSE nodes, calls `internal/client`.
- `internal/wire`: FlatBuffers types, the schema, the generated file, the raw header codec, and the conversion of errno, open flags, and rename flags between the host and the wire (the identity on Linux). No HTTP, no FUSE, no `os`.
- `internal/local`: the directory, the inode map, handles, locks, and the pipe used by splice. Owns every `os` call and the error sentinels.
- `internal/client`: the POST, the websocket, the `join` stream, and the raw connection.

## Testing

- `internal/local` against `t.TempDir()`: every M1 operation, path escape, errno, inode stability across rename.
- `internal/wire`: a round trip of one request and both response shapes. The buffer carries the `FSR1` file identifier.
- Lock grant, conflict, partial unlock, release fan-out and rejoin are tested with the lock table.
- A real mount is not a unit test. It belongs in the README smoke checklist.
- Cost: one POST per FUSE call, or one websocket frame per FUSE call on a shared socket, except `reads`, which carries up to 256 small files (up to 1 MiB) from one listing, except `readdirs`, which carries up to 32 child directories (within the batch budget) from one listing, and except a write, which is one call per contiguous 1 MiB or per `release`. A read or write inside the raw window is one frame on a raw connection instead. Each POST mount also holds one `join` stream. `setlkw` does not hold a stream of its own.

## Benchmarks

The runs on record are a local directory, kvfs, s3fs, and NFS through FUSE, plus the DuckDB read. The numbers and the method are in `Benchmark.md`.

## Out of scope

Hardlinks (`ansible.tar` has none), extended attributes, ACLs, device nodes, FUSE 2, Windows, a macOS server, accounts, TLS, a durable inode map, WAL.

## Vocabulary

- **namespace**: the tenant directory name under `data/`.
- **inode**: the protocol's number for a path, assigned by the server, root is `1`.
- **fh**: the server's number for an open file.
- **method**: the lowercased FUSE operation named in the envelope.
- **relay**: applying one request to the local tree.
