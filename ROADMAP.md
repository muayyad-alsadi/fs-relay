# Roadmap

## Coming Next

- macOS through FSKit, for Macs where a kernel extension is not wanted. Gate: a stable go-fuse v3, whose FSKit mount reports `ENOSYS` for cache notifications today, and the Mac notify result from check 4 of the macOS smoke list, which has not been run yet. Until then the 1 s attribute and entry timeout bounds how stale a Mac mount can be.
- `fs-relay` on macOS. A user-space process on a local directory, so it fits the rootless rule: no macFUSE, no kernel extension, no sudo. The work is the Darwin port of `internal/local`; the list of what fails to build, and the APFS, TCC and `fsync` notes, are under "macOS: Server" below.
- Zero-copy on macOS, in two halves under "macOS: Zero-copy on the mount" and "macOS: Zero-copy on the server". The server half fits now: `sendfile(2)` is a user-space call. The mount half waits on macFUSE's new channel API, which is FSKit-only and C-only today. Kernel socket APIs (`sock_receivembuf`, `sock_sendmbuf`) need a kernel extension, so they stay out; see "Tried and dismissed".
- an HTTP interface so that we can run [duckdb httpfs core extension](https://duckdb.org/docs/2.0/core_extensions/httpfs/https) `SELECT max(column_a) FROM 'https://domain.tld/file.parquet';`
  - support range queries
  - use bearer token
  - benchmark against
    - `python -m http.server`
    - `python -m aiohttp.web -H localhost -P 8000 aiohttp.web:static_handler`
    - apache http server (docker or podman `docker run -d --name my-apache-app -p 8080:80 -v "$PWD":/usr/local/apache2/htdocs/ httpd:2.4`)
    - nginx server (docker or podman `docker run -d --name my-nginx-app -p 8080:80 -v "$PWD":/usr/share/nginx/html:ro nginx:alpine`)
    - lighttpd server (docker or podman `docker run -d --name my-lighttpd-app -p 8080:80 -v "$PWD":/var/www/localhost/htdocs/:ro sebp/lighttpd`)
- an admin web UI
  - showing currently connected clients
  - show available namespaces (drop down)
  - a file manager that lists current working directory (go up one level, or deeper one level), download or upload a file
- mDNS / Apple Bonjour / Avahi
  - objective service discovery for HomeLabs as simple as `http://fs-relay-lab1.local/`
  - can be achieved using `avahi-*` linux commands
- integrate with systemd using `~/.config/systemd/user/fs-relay@.service`
- `fs-relay-router` clustering mechanism (sharding, replication, ..etc)
  - first iteration just distributes load on exact copies of same road-only files
  - `fs-relay-router` operates just like a web reverse proxy

## Limits to revisit

`docs/limits.md` lists every size and count limit between the mount and the server, sorted into three groups: planned (the client splits ahead of time), refused (a defined error), and undefined. Each entry below names its `L` number there. Order: L1 to L4 first, because they fail in ways a caller cannot handle.

- L1, reply cap on the mount. `internal/client/client.go` and `internal/client/ws.go` read replies through `wire.MaxBody` (about 1.06 MB), a request guard reused on the wrong side. A listing over about 15,600 entries fails: HTTP gives a decode error, and the websocket closes the session, which then drops again on the next `ls`. First, confirm it on a loopback mount with a directory of 20,000 entries, over HTTP and over the websocket. Then give replies their own bound: none, or a sanity bound near 1 GiB so a corrupt length cannot take all memory. Add a test that lists a directory larger than `MaxBody` over both transports.
- L2, `readdirs` under the same cap. `fetchDirs` in `cmd/fs-relay-bind/prefetch.go` counts 32 directories, not bytes, so 32 directories of about 500 entries exceed the cap, and over the websocket the failed prefetch drops the session for every call. Fixed by L1. Also consider closing a batch at a byte budget, as `prefetch` already does for files.
- L3, no bound on a listing the server builds. `listDir` in `internal/local/dir.go` holds the whole directory in one reply; 10 million entries is about 700 MB of server memory, at a client's request. Decide between paging (an offset or cookie in `readdir`, more round trips, a stable order needed) and a server memory budget that refuses with a defined errno. This is where the guard on listings belongs, not on the mount.
- L4, event queue on the mount. `evicts` is a channel of 32 in `internal/client`. When it is full the websocket reader stops, and call replies wait behind it. If `kernel.loop` is then inside a kernel notify that waits on a FUSE request, which waits on one of those replies, the mount stalls. Not seen; write a test with a burst of more than 32 changes during reads to confirm or rule it out. A fix is a reader that never blocks on events: an unbounded queue, or coalescing events per inode.
- L5, `resolve` has two rules that fail differently. Over 128 paths or 512 KiB (`MaxPathVector`, `MaxPathBytes` in `internal/wire`) the body does not decode: HTTP answers 400, and the websocket closes the session. Over 32 distinct prefixes the handler returns `EINVAL`. A path-based client cannot count prefixes reliably ahead of time, so it cannot plan a split. Pick one public rule a client can count before it sends (for example, at most N entries, duplicates included), keep the decoder bound only as an abuse guard above it, and state the rule in `SPEC.md`.
- L6, request cap on the server. `MaxBody` on requests is correct and stays. Revisit only if a request type needs more room than one write.
- L7, server event queue (`pubQueue`, 64, `cmd/fs-relay/hub.go`). Undefined on the websocket. A full queue ends the stream. On the join stream every event is kept as owed. On the websocket only lock releases are; an eviction that did not fit is dropped, and queued events are not moved to owed on detach. A rejoin queues at most 64 owed events, the rest wait for a later rejoin, and owed events expire with the 8-second hold. The mount does not clear its caches on reconnect, and its prefetched small-file bodies and directory listings have no timeout, so a lost eviction can leave them stale until the next eviction for that name. Fix: owe evictions on the websocket as the join stream does, or have the mount drop its prefetch caches whenever its stream restarts (simpler, and covers expiry of the hold too). Add a test that overflows the queue and then reads the changed file.
- L8, `reads` batch of 32 files of at most 64 KiB. Planned on both ends. Optional: a byte budget instead of a count of 32.
- L9 to L12, `MaxWrite`, read size, `MaxCopy`, the raw window. Set by FUSE, a `uint32`, or pipe sizes. No change.
- L13, `MaxNamespace` 64. A choice, not a need; the real bound is the 255-byte file name limit. Low priority.
- L14, mount caches (`maxHeld` 64 MiB, `maxDirs` 8,192, `cmd/fs-relay-bind/cache.go`). When full, new entries are not kept and nothing is evicted, so the first 8,192 directories win. Consider a share of memory and a least-recently-used order.
- L15, 512 bytes of error text kept from a failed reply. Fine; no change.

## Done

- a web server that servers the shared directories over a custom wire protocol on top of HTTP, and refuses unexpected positional arguments with usage and exit code 2
- a rootless remote client that connects to the server and mounts a share into a directory using Linux Fuse v3
- token based security
- Linux Kernel specific optimizations: zero-copy routines reducing context switching, memory allocation and fragmentation, ..etc.
- specialized end point for large files
- Self-update and release checks: `fs-relay` and `fs-relay-bind` accept `update`, `version`, and `help` subcommands (plus `-update`), verify release tarballs using the SHA-256 digest from release metadata first and falling back to `checksums.txt` when metadata has no digest, preserve installed binary permissions, and cache release checks in `fs-relay` for 12 hours (`FS_RELAY_NO_UPDATE_CHECK` skips the check).
- get sqlite working; `fs-relay-bind` drains write-behind before unlocking and drops cached attributes and small-file bytes on lock grant.
- Benchmark serving millions of rows to DuckDB.
- CLI ergonomics: `-version` prints the build, `-h` prints purpose-driven help, and flags after the mountpoint get a hint.
- Startup validation. The server creates and logs the data root, locks it against a second `fs-relay` process unless `-force-multi-serve` is passed, refuses a path that is not a directory, and never creates a namespace; a missing namespace is 404. The mount requires a single non-empty mountpoint argument, checks its mountpoint before connecting, and a non-empty directory needs `-force-existing-mnt`.
- CLI ergonomics: `-version` prints the build, `-h` prints purpose-driven help, and flags after the mountpoint get a hint.
- Lock release hardening: the wake-up is a coalescing broadcast, a failed close still drops its locks, an owner tracks up to two handles with an overflow so any recorded close drops it, and `setlkw` records its waiter under the lock mutex on `EAGAIN` and wakes readers on write-to-read downgrades while keeping waiters active across multi-waiter retries.
- Advisory record locks. `getlk`, `setlk` and `setlkw` reach the server, which owns one table per namespace, so two mounts of one name exclude each other. A holder is the mount's client id plus the kernel owner, because a classic POSIX lock is per process and two mounts never share one. The table keeps one record per locked inode: counts for the pending byte, the reserved byte and the 510-byte shared range, and an overflow list for any other range. A release is one event, sent only when a mount is waiting; a commit nobody waits on sends nothing. `flock` shares the table as a whole-file entry. A mount that does not rejoin loses its locks when the 8s hold expires. `SPEC.md` has the contract. Verified 2026-11-03 on Linux 6.12.113, SQLite 3.46.1, rollback journal: two mounts, four writers split across them committed 200 rows with four distinct markers, and `PRAGMA integrity_check` was `ok` from both mounts. A reader on one mount held a transaction for 2s and a writer on the other waited 1.4s, then committed, with no `database is locked`. A new reader was held at the pending byte while a writer waited, then granted after it finished. Killing a mount that held a write lock released it after 8s. `flock` conflicted and released across mounts. A read-only open takes no server handle; its close drops only the owners that locked through it, so a `cat` on one mount cannot drop a worker's locks on the same mount.
- Interrupt and busy-mount shutdown: `fs-relay-bind` unmounts cleanly within 2s on `SIGINT` or `SIGTERM`, or detaches lazily (`fusermount3 -uz` / `MNT_DETACH`) and exits non-zero when open files or a stalled flush keep the mount busy.

## Yet to be done

The calls a single program uses are in: create, open, read, write, close, fsync, mkdir, rmdir, unlink, rename, symlink, getattr, setattr, readdir, statfs, access, and the advisory record locks. What remains below is either outside a one-token mount, or a refusal POSIX already allows. Each one says what it would take, what refusing costs, and whether a program handles the error.

### Outside this system

Both ends run as one non-root user. A client that presents the token acts as the server's user. The client's uids and the server's uids are numbers from two machines, and they do not name the same people. `-allow_other` lets another local user see the mount. That user still presents the same token, so the server still sees its own user. There is no second principal to grant a right to.

ACLs. An ACL names users and groups. This server has one user, the one it runs as, so an entry for any other uid would point at someone who never connects. Base POSIX does not require ACLs. `getfacl` and `setfacl` see `EOPNOTSUPP` and stop. Programs that open files follow the mode bits, which are the server user's bits. They do not mis-read a file because an ACL was absent.

Extended attributes. These are the named blobs beside a file. `security.selinux` and `security.capability` are the SELinux and capability labels, and setting them takes a privilege neither end has. `system.posix_acl_*` is the ACL above. `trusted.*` takes `CAP_SYS_ADMIN`. The class a normal user can write is `user.*`, which some backup tools copy when asked (`tar --xattrs`, `rsync -X`). Base POSIX does not include any of them. The kernel turns the first `ENOSYS` into `EOPNOTSUPP` and stops asking. Default tar, rsync, SQLite and DuckDB never look. A tool that was asked to copy attributes reports the error on that file and still copies the bytes.

Device nodes. FUSE has `mknod`, and the kernel accepts it. A character or block device needs `CAP_MKNOD` on the client and again on the server. Both ends are non-root, so the call is `EPERM` on a local disk too. Returning `EPERM` is the POSIX result. `mknod` of a device fails in the caller's hands, and nothing else changes.

`access` today runs `faccessat` as the server user. That matches the token: the client is that user. It is not a stand-in for the client's local uid.

### Possible later, and safe to refuse

POSIX allows a filesystem to refuse these. The caller gets an error on that call. The rest of the file still reads and writes.

Hard links. FUSE implements `link`, and a non-root process can create one. The rule is the same as a local disk: both names in one filesystem. Here that filesystem is one namespace, the tree under `data/<namespace>/`. A link that would leave the namespace is `EXDEV`. The name map is one path per inode today (`byIno` holds one string). A link is a second path on the same inode, with `nlink` above 1, and unlinking one path leaves the inode while a path remains. The host call is `link` inside that directory. Leaving it unimplemented is conforming: `link(2)` returns `EPERM` when the filesystem has no hard links. SQLite and DuckDB do not make hard links. `tar` and `rsync` of a tree that contains some do not invent a shared inode. They print the error for that member. `ansible.tar` has none.

Fifos. FUSE `mknod` of `S_IFIFO`, and a socket, need no capability. A non-root server can `mkfifo` inside the namespace. Opening the fifo blocks until the other end opens, and that wait has to sit off the FUSE handler or the mount stalls. A program that needs a named pipe sees `ENOSYS` today and reports it. Pipes between programs on one client use the kernel pipe, which never comes to the server.

`flock`. A whole-file advisory lock on one open. Linux SQLite uses the byte-range locks above, not `flock`. The same table can hold it as one whole-file entry. It conflicts with other `flock` locks. It does not conflict with a byte-range lock. Today the kernel keeps `flock` inside one mount. A second mount does not see it. Programs that use `flock` across two mounts can both hold it, the same hole as record locks, and the fix is the same table.

`fallocate`. Reserving a range is an optimization. POSIX allows `EOPNOTSUPP`, which is what the caller sees now. SQLite writes the bytes instead and continues.

`RENAME_EXCHANGE` and `RENAME_WHITEOUT`. These are Linux flags, not POSIX. `EINVAL` is the right refusal. `RENAME_NOREPLACE` already works. `mv` of a file does not need the exchange flag.

Directory `fsync`. Committing a rename can be done by the server, on the parent directory, inside `rename`, `create` and `unlink`. The client then has nothing to wait for. A client `fsync` of a directory is `ENOSYS` today. Tools that check the error treat `EOPNOTSUPP` as "this filesystem cannot", and the server-side sync is what actually makes the name durable.

Shared maps. `MAP_SHARED` on one mount is that mount's page cache. Another mount does not see those bytes through its own mapping. WAL needs the `-shm` file mapped that way by every process, so WAL fails, and that stays out. A program that only reads and writes, without mapping, is unaffected. An eviction still drops cached bytes when it arrives. A missed one stays stale until the 1s attribute timeout.

## macOS

The mount client, `fs-relay-bind`, builds for macOS on Apple silicon and Intel, with cgo off, and ships as `fs-relay-macos-universal.zip`. The server does not run on macOS; it stops where the Server section below says. `docs/howto-macos.md` is the install guide. No Mac mount has been run yet; see the macOS client run record below.

Last verified 2026-11-03, from source, on a Linux host. go-fuse is the pin in `go.mod`, v2.11.0. macFUSE notes are 5.1.0 (2025-10-30) and 5.5.0 (2026-10-17). `GOOS=darwin GOARCH=arm64 go build` was run for both commands. No Mac was available, so nothing was mounted.

| Bridge | macOS | What the kernel sees |
| --- | --- | --- |
| macFUSE kernel extension, the default | The 5.1.0 package lists macOS 12 through 26 | Its own `/dev/fuse`, ABI 7.8 through 7.19. Apple silicon loads the extension with Reduced Security. `FUSE_FSYNC` is on its feature list. |
| macFUSE FSKit, `-o backend=fskit`, local volume | 15.4 and later. 5.1.0 calls the `local` option experimental | FSKit. Slower than the extension, no FUSE notification API, most kernel mount options absent. |
| macFUSE FSKit, non-local volume | 26 and later. This relay is non-local | Same FSKit limits. No per-file `fsync` callback. On macOS 27 a flush error cannot come back from `close`. |
| FUSE-T, NFS or SMB | Its current builds; no kernel extension | A local NFS or SMB mount. The NFS backend ignores the daemon's attribute timeouts, and the kernel can take locks without a FUSE call. |
| FUSE-T, FSKit | 26 and later | FSKit, through FUSE-T. |
| FSKit, called directly | The API is 15.4 and later; a non-local volume is 26 and later | A Swift or Objective-C file-system extension. A second frontend beside go-fuse. |

libfuse3 on the macFUSE FSKit backend arrived in 5.1.0. 5.5.0 tracks libfuse 3.18.3. Through mid-2025 that backend had no libfuse3.

### macOS: Mount (`fs-relay-bind`)

`fs-relay-bind` is a go-fuse node filesystem. The calls this wire makes are the low-level shape, a parent inode and a basename. `lookup` is an inode and a name. macFUSE's libfuse 2 high-level API is the other shape, a full path, with the library holding the inode map. That path API would fight the protocol, and it is optional. The low-level API is inode and name, and macFUSE has shipped it beside the path API for years. libfuse3 on macFUSE is that same shape. Inode and basename are not what keeps the mount off macOS.

go-fuse v2.11.0 still mounts on the macFUSE kernel extension without cgo. `fuse/mount_darwin.go` execs `mount_macfuse`, or `mount_osxfuse` if that is what is installed, and takes the device fd back over a socketpair. `fuse/request_darwin.go` negotiates minor 19 (`_OUR_MINOR_VERSION`), where the Linux file negotiates 28. `fuse/splice_darwin.go` turns splice off. A pure-Go mount on the kext, at that lower ABI, is the first thing to try. It was not run here.

The mount builds for `darwin/arm64` and `darwin/amd64` with cgo off. The splice package is not imported on Darwin, so the build reaches go-fuse's own mount code. A large read takes the buffer path, one copy from the socket into the reply, because macOS has no `splice(2)`. A write above the raw window uses the raw connection as on Linux. Release builds stitch the two builds into one universal binary and zip it. `fs-relay-bind update` on a Mac fetches that zip.

Record locks. On macFUSE 5.5.0 or newer with the kernel extension, `fcntl` and `flock` locks reach the server, so a Mac mount and a Linux mount of one name exclude each other. Before 5.5.0, or when the kernel offers no lock capability, a lock is held by that Mac only, and the mount prints one warning at start. Timed locks and PID-filtered lock queries are not supported. go-fuse's own macOS notes say locks are unsupported on both bridges; that is out of date for the kernel extension. Whether FSKit forwards locks is not documented.

Finder metadata and statfs. The mount passes `noappledouble`, so `._*` and `.DS_Store` files are refused and never reach the server, and `volname` carries the namespace name. macOS asks for `STATFS` continuously, so the mount answers it from a 1 s cache.

Linking libfuse 3 or FUSE-T is the path that needs cgo. cgo drops a pure-Go static build and an easy cross-compile, and it forces macOS CI runners. That cost belongs to leaving go-fuse, not to the first mount on the kext.

Finder and Spotlight will write `.DS_Store` and `._*` AppleDouble files and will index the volume. macFUSE options to weigh are `noappledouble`, `noapplexattr`, `nobrowse`, and `volname`. A `.metadata_never_index` file keeps Spotlight off the tree. go-fuse's Darwin mount already passes `iosize` from `MaxWrite`.

Durability follows the bridge. On the kernel extension, `FUSE_FSYNC` is a supported operation, so an application `fsync` can become the server's `fsync` and reach disk. FSKit has no per-file `fsync` callback, so an `fsync` on an FSKit mount can return without the server having synced. On macOS 27 a flush failure is logged and does not come back from `close`. A macOS FSKit mount is weaker on durability than a Linux mount.

Hosted macOS CI cannot load a kernel extension, and it cannot be relied on to mount an FSKit volume. Mount tests are manual, or they run on a self-hosted Mac. Server tests need no mount. They can run in CI once the Darwin build below is green.

Bundling is a license choice, made before either bridge is shipped. macFUSE's license (read 2026-11-03) allows source and binary redistribution with its notices, and forbids bundling the binary with commercial software, including an automated download or install, without prior written permission. The kernel extension has been closed source since 3.9 (May 2019). FUSE-T's binary license (read the same day) is free for non-commercial use. Commercial use or bundling needs a commercial license from its authors. The libfuse it carries is LGPL. The open choice is whether the user installs the bridge or this project does.

### macOS: Zero-copy on the mount

A large read on Linux is spliced from the raw socket into a pipe, and go-fuse splices that pipe into `/dev/fuse` (`ReadResultPipe`). On Darwin, go-fuse's splice is compiled out, and macOS has no `splice(2)`. The macFUSE device takes a buffer. libfuse's own splice path looks for `FUSE_CAP_SPLICE_WRITE` and for `/proc/sys/fs/pipe-max-size`, then copies.

The read that remains is one copy, from the socket into the buffer handed back with `ReadResultData`. A pooled buffer keeps Go from copying again before the kernel copies. A large write is already one `writev` of the 16-byte header and the bytes FUSE placed in a buffer. FUSE-T copies once more, through NFS or SMB.

`iosize`, which the Darwin mount helper already sets from `MaxWrite`, is the size the kernel asks for in one read. macOS readahead is weaker than Linux, so the mount's own readahead and the existing small-file prefetch carry more of the sequential read than they do on Linux. Large reads on a Mac use the buffer path. Raw writes work as on Linux.

macFUSE 5.3.0 (2026-06-08, [release notes](https://macfuse.github.io/2026/06/08/macfuse-5.3.0.html)) added zero-copy reads and writes, with conditions:

- Only on the FSKit backend. The notes tie the two new `FUSE_INIT` flags, `FUSE_DARWIN_REPLY_BUF` and `FUSE_DARWIN_PAYLOAD_BUF`, to FSKit. The kernel extension, which this mount uses, is not named.
- Only through `MFMount.framework`, a C API for the new channel between macFUSE and the file system process. The notes say parts of it may still change. libfuse 2 and 3 gained support for it. go-fuse speaks the device protocol in Go and has no binding to that framework.
- The copy it removes is between macFUSE and the file system process. The copy from the network socket into the reply buffer stays.

What it would take: cgo and a link to `MFMount.framework`, or a Go implementation of the channel once Apple and macFUSE stabilize it, plus a switch to the FSKit backend. FSKit has no cache notification and no per-file `fsync` callback today (see the bridge table above). It fits the rootless rule, because FSKit needs no kernel extension, but it costs the pure-Go, cgo-off build. Gate: a stable channel API, a go-fuse or Go binding for it, and a Mac measurement that shows the saved copy matters next to the network.

### macOS: Server (`fs-relay`)

`fs-relay` is a user-space process on a local directory. It mounts nothing, so it needs none of macFUSE, FUSE-T, or FSKit.

`GOOS=darwin GOARCH=arm64 go build ./cmd/fs-relay` fails in `internal/local`. The compiler stops after ten errors. The ones it printed, and the Linux-only symbols past that cutoff:

- `dir.go` copies `os.FileInfo.Sys()` as `*syscall.Stat_t` and reads `Atim`, `Mtim`, `Ctim`. On Darwin those Go fields are `Atimespec`, `Mtimespec`, `Ctimespec`, and `Birthtimespec`. `attr.go` reads the same `Atim` names on `unix.Stat_t`, which uses the same Darwin names. The C struct spells them `st_atimespec` and so on. `Birthtimespec` has no field on this wire.
- `unix.Statfs_t` has no `Namelen` or `Frsize` (`attr.go` `statfs`).
- `unix.UTIME_OMIT` and `unix.UTIME_NOW` are undefined (`attr.go`).
- `unix.Renameat2` and `unix.RENAME_NOREPLACE` are undefined (`dir.go`). `renameatx_np(2)` is the rename that takes flags. `RENAME_EXCL` and `RENAME_SWAP` cover `RENAME_NOREPLACE` and `RENAME_EXCHANGE`.
- `setattr` on an open handle builds a `/proc/self/fd/N` path (`attr.go`). That path is Linux.
- `unix.CopyFileRange`, `unix.Splice`, and `F_SETPIPE_SZ` exist in `golang.org/x/sys` v0.49.0 for Linux and are absent from its Darwin files. The compiler had already stopped before them.

A first server maps the two rename flags, copies a byte range with `read` and `write`, serves `/raw` as a buffered copy, and keeps HTTP, the websocket, and FlatBuffers as they are.

APFS is case-insensitive by default, and it normalizes names. A Linux client assumes case-sensitive bytes. `A` and `a` collide, a case-only rename does not behave as it does on ext4, and two names that differ by normalization can be one directory entry. Query the volume with `pathconf(_PC_CASE_SENSITIVE)` or `getattrlist`, and advertise the result on the handshake, so a mount can show what it was given.

`fsync` in `internal/local` is `os.File.Sync`. On Darwin that is `fcntl(F_FULLFSYNC)` (`internal/poll/fd_fsync_darwin.go` in the Go tree), which pushes to the platter. It falls back to `fsync` when the volume returns `ENOTSUP`, as some SMB mounts do. A raw `unix.Fsync` does not. `F_FULLFSYNC` is slow, so the server stays on `Sync` and does not grow a second call. The mount side is the other half: an FSKit mount may never deliver that `fsync`, so the durable call on the server only runs when the bridge actually sends `FUSE_FSYNC`.

An audit of this tree found no `O_DIRECT`, `O_PATH`, `O_TMPFILE`, `statx`, `fallocate`, `posix_fadvise`, or inotify. A later change that wants one of those maps it first: `O_DIRECT` is `fcntl(F_NOCACHE)`, `fallocate` is `F_PREALLOCATE` plus `ftruncate`, and directory watches are FSEvents or kqueue. `O_PATH`, `O_TMPFILE`, and `statx` have no Darwin twin of the same shape.

macOS TCC blocks a process from `~/Documents`, `~/Desktop`, and external volumes unless it has Full Disk Access. A server run as a daemon needs that permission, or it fails those trees with a permission error that looks like a relay bug.

### macOS: Zero-copy on the server

`/raw` is two splices through a pipe grown with `F_SETPIPE_SZ`. A read is file to pipe to socket. A write is socket to pipe to file. `copyfilerange` is one `copy_file_range(2)` between two open files, at the two offsets.

Darwin has no `splice(2)` and no `F_SETPIPE_SZ`. A pipe stays at the kernel's fixed capacity, and it cannot join a file to a socket. The closest call is BSD `sendfile(2)`:

```c
int sendfile(int fd, int s, off_t offset, off_t *len,
             struct sf_hdtr *hdtr, int flags);
```

`fd` is a regular file and `s` is a stream socket. The kernel sends the file's pages to the socket. `sf_hdtr` attaches a header and a trailer in the same call, which is where the 16-byte raw reply header goes, and those few bytes are copied from user space. That is the read half. Nothing sends a socket into a file. An upload is `read` and `write`.

If the header is a separate write ahead of `sendfile`, Darwin's coalesce flag is `TCP_NOPUSH` on the socket. This tree never sets `TCP_CORK`. Set `TCP_NOPUSH` before that header write and clear it after `sendfile`, or the header goes out as its own small segment.

`copy_file_range(2)` has no range-shaped counterpart. `clonefile(2)` and `fclonefileat(2)`, since 10.12, make an APFS clone of a whole file at a new path on the same volume. The destination must not exist, and a cross-volume clone returns `EXDEV`. `copyfilerange` writes a byte count into an existing handle at `offset_out`. `copyfile(3)` with `COPYFILE_CLONE` is that same whole-file clone, and otherwise copies in user space. A Darwin server copies the range.

Kernel socket APIs. Inside the macOS kernel, network data lives in `mbuf` chains. `sock_receivembuf()` and `sock_sendmbuf()` receive and send those chains, socket callbacks report events, and the `mbuf_*` calls edit them. All of them are kernel programming interfaces: only a kernel extension can call them. Apple lists the socket KPIs as deprecated since macOS 10.15 and points to NetworkExtension instead ([Apple, kernel extensions](https://developer.apple.com/tw/support/kernel-extensions/)). A kernel extension needs root to install, a user approval, and Reduced Security on Apple silicon. That breaks the rootless rule, so this path stays out; see "Tried and dismissed". (Apple forum thread [782023](https://developer.apple.com/forums/thread/782023) is about reading kernel backtraces; it names `sock_upcall` and `sock_socket` in passing and is not a reference for zero-copy.)

Socket-to-socket splicing. OpenBSD has it in user space: `setsockopt(src, SOL_SOCKET, SO_SPLICE, &dst, sizeof(dst))` makes the kernel move every byte from one TCP socket to another, with no root. macOS and Linux have no such option. On Linux the same move is two `splice(2)` calls through a pipe. It matters to a socket-to-socket relay, which this server is not: the server moves file to socket and socket to file. It would matter to `fs-relay-router` under Coming Next, which forwards connections like a reverse proxy. A general `SO_RELAY` option, as below, exists on no system today. Adding one is a kernel change, outside what this project can ship.

```c
setsockopt(source_fd, SOL_SOCKET, SO_RELAY,
           &destination_fd, sizeof(destination_fd));
```

### macOS client run

Recorded 2026-12-09.

- Built and unit-tested on Linux only. The Darwin builds (`darwin/arm64`, `darwin/amd64`, cgo off) compile and the platform-neutral tests pass. No Mac mount has been run: not the kernel extension approval, not a mount, not locks across a Mac and a Linux mount, not Finder, not `fs-relay-bind update` from a previous release.
- The checks still to run on a Mac are in the README smoke check. Check 4 decides the FSKit gate under Coming Next. Timing alone does not prove a notification, because an entry primed 900 ms earlier can expire 100 ms after the change. So check 4 records the interval from priming to the change and from the change to the look, and runs a control: the same change made directly in the server's data directory, which sends no notification and must show only after the timeouts (1 s for entries and attributes, 500 ms for a missing name).
- Linux non-regression, `main` at `147f7a6` against the branch at `76cb034`, on one 12-CPU Linux host (kernel 7.3.8):
  - The Linux client's hot functions call the same functions with the same inlining. `node.Lookup`, `node.Statfs`, and `handle.Read` came out 56 to 81 bytes smaller. The others are the same size.
  - Micro-benchmarks, 10 runs, benchstat: `lookup` and `read` message round trips use the same allocations and bytes as `main`, with time inside the noise. Server `lookup` is no slower.
  - Real FUSE mount over loopback, 7 alternating runs each, median: 1 GiB sequential read 4.98 s on `main` and 4.82 s on the branch; 256 MiB write with fsync 2.50 s and 2.38 s; find and cat of 5,000 small files 2.35 s and 2.44 s; stat of 2,000 deep paths 2.00 s and 1.86 s. Every difference is inside the run-to-run spread of about 0.5 s. The server's page cache stayed warm, because dropping it needs root.
  - The DuckDB comparison in `Benchmark.md` was not rerun. It needs two machines and the taxi dataset. The README numbers are unchanged.
- `resolve`: one 32-component path costs 135 µs against 2.79 ms for 32 `lookup` calls on the same tree.

## Tried and dismissed

MessagePack was the wire, and it was replaced by FlatBuffers. A JSON body that carried file bytes as multipart was implemented on a side branch and left out. The README records both trials. The rest of this list was not built.

- JSON as the call body, including `multipart/form-data` with an `application/json` part and an `application/octet-stream` part. It can carry file bytes. It stayed out so the server has one encoding.
- A different HTTP status per errno: the errno belongs in `error.code`; statuses stay 200, 400, 500.
- Host `st_ino` as the protocol inode: the namespace directory is not inode 1, and a copy would change it.
- A durable inode map: a restart is a remount.
- A path-only protocol: the wire mirrors FUSE inodes so relaying stays thin.
- JSON-RPC ids on the POST body: the HTTP exchange already correlates. The websocket carries its own id because many calls share the socket.
- MessagePack as the wire. FlatBuffers is faster on the same mounts and is the only encoding now.
- A line-oriented join stream. The join response is length-prefixed FlatBuffers frames. A short read ends the stream, and the mount rejoins.
- kvfs shard levels: there is one directory tree.
- Blocking `setlkw` inside one plain request: a dropped connection could not rejoin the wait.
- WAL for M3: it needs shared memory between processes, which the mount does not provide.
- A generic `batch` method, including one with `$id.field` references. The mount already knows the inodes a listing will read, and one batch response would wait on its slowest call. `reads` and `readdirs` are the narrow forms that match a listing.
- Hardlinks, xattrs, ACLs, devices, FUSE 2, Windows, accounts, TLS.
- A macOS kernel extension for zero-copy sockets (`sock_receivembuf`, `sock_sendmbuf`, `mbuf` chains). It needs root to install, a user approval, and Reduced Security on Apple silicon, and Apple deprecated these KPIs in 10.15. fs-relay stays rootless. `sendfile(2)` is the user-space read half on a Mac server.
- `tee`: nothing fans file bytes out to more than one reader.
- `vmsplice`: the Go garbage collector may reuse gifted pages, and the FUSE device copies them anyway.
- `MSG_ZEROCOPY`: go-fuse reuses its request buffer when the handler returns.
- Splice of a websocket write: the client must mask every frame it sends, and a splice cannot XOR.
- Splice out of a chunked HTTP body: the chunk parser has already copied the bytes into a buffer.
