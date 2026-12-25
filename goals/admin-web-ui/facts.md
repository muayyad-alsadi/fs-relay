# Facts: Admin web UI

Checked against `main` at `3720fc4` on 2026-12-25. Line numbers can move; find the symbol with ripwire.

## Where Issue 48 and the Code Differ

| Issue 48 says | The code | Use |
|---|---|---|
| `h.evict(ns, []uint64{parentIno, fileIno})` | `hub.evict(ns string, changes []wire.Change)`; a change is `{Parent, Name}` (`cmd/fs-relay/hub.go:187`) | One `wire.Change` with the parent inode and the file name |
| `WriteFileRel` returns the parent inode | The caller needs the stored name too, because a Mac volume can spell it in another way | Return `[]wire.Change` |
| Snapshot returns client IDs | `member.id` is `<uuid>.<signature>` (`cmd/fs-relay/id.go`) | Return the UUID only |
| Endpoints "behind token auth" | `withToken` accepts only the `Authorization` header (`cmd/fs-relay/token.go:89`), which a browser does not send on navigation | Decision D1 in `goal.md` |
| Put the functions in `tree.go` | `local_test.go` has 902 lines, and the limit is 1,000 | New `browse.go` and `browse_test.go` in `internal/local` |

## Verified Current State

- **Routes**: `handler` (`cmd/fs-relay/serve.go:19`) registers every route on one mux and wraps it in `withToken`. Only the path `/` skips the token. `cmd/fs-relay/router.go` already uses an outer public mux around a protected mux.
- **Timeouts**: the server sets only `ReadHeaderTimeout` (5 s), so a long upload is not cut.
- **Hub**: `hub.mu` guards `rooms`. `room.live` maps the client ID to a `member`; `member.ws` is true for a websocket and false for a join stream. A `-post` mount uses the join stream. `room.hold` has mounts that left in the last 8 s; they are not connected.
- **Evictions**: `hub.evict` also keeps the change for a mount in its 8 s hold. On the mount, `kernel.drop` drops the parent listing, the cached small file, and the kernel entry for that name.
- **Inode map**: `names.byPath` maps a path to its inode number. A path that no call has touched has no number. `Tree.assign` creates one; a listing for the page MUST NOT call it, or browsing makes the map grow.
- **No number means no eviction**: a mount knows a directory only by its number, so a parent with no number is in no mount's cache. An upload gives its directory a number, so that it can follow a rename.
- **Path rules**: `OpenReadOnly` and `openNSRoot` (`internal/local/path.go:162`, `:186`) open inside `data/<ns>` through `os.Root`. `oneName` checks one file name. `under` refuses a path that climbs out.
- **Spelling on a Mac**: `storedRel` and `storedPath` give the spelling that the volume stores. The inode map uses that spelling. On Linux both return the path unchanged.
- **Rename rules**: `rename` (`internal/local/dir.go:519`) calls `renameAt`, then `forget` and `shift`. A replaced file loses its old inode number. `wire.RenameNoReplace` works on Linux and macOS through `renameAt`.
- **Tree lock**: `Tree.op` is a read-write lock that each call takes. A stream of file bytes under its write lock would stop every mount.
- **Downloads**: `serveHTTPFile` uses `OpenReadOnly`, `setHTTPFileHeaders`, and `http.ServeContent`.
- **Namespace names**: `wire.CheckNS` allows URL-safe characters, up to 255 bytes. `Tree.CheckNamespace` refuses a symlink.
- **Embedding**: no file uses `go:embed` yet. It is in the standard library.
- **Cross-site requests**: Go 1.26 has `http.CrossOriginProtection`, which refuses a cross-origin `POST` or `PUT` from a browser.

## Interface Contract

```go
// internal/local/browse.go

// DirItem is one row of a listing for people.
type DirItem struct {
	Name  string
	Kind  string // "file", "dir", "link", or "other"
	Size  int64
	MTime time.Time
}

func (t *Tree) Namespaces() ([]string, error)
func (t *Tree) ReadDirRel(ns, rel, after string, limit int) (items []DirItem, next string, err error)
func (t *Tree) WriteFileRel(ctx context.Context, ns, dir, name string, r io.Reader, flags uint32) ([]wire.Change, error)

// cmd/fs-relay/hub.go

// clientInfo is one connected mount. ID has no signature.
type clientInfo struct {
	ID        string `json:"id"`
	Transport string `json:"transport"` // "ws" or "join"
}

func (h *hub) snapshot() map[string][]clientInfo
```

| Route | Auth | Result |
|---|---|---|
| `GET /ui/`, `/ui/app.js`, `/ui/app.css` | none; no data in them | The page |
| `POST /ui/login` | admin token in the body | `204` and the cookie, or `401` |
| `POST /ui/logout` | none | `204`; clears the cookie |
| `GET /ui/api/namespaces` | cookie or bearer | Names, with the connected mounts of each |
| `GET /ui/api/list?ns=&dir=&after=` | cookie or bearer | One page of `DirItem`, with a `next` link |
| `GET /ui/api/file?ns=&path=` | cookie or bearer | The file as an attachment |
| `PUT /ui/api/file?ns=&dir=&name=&replace=` | cookie or bearer | `201` stored, `409` exists |

## Invariants

1. Only `internal/local` touches the filesystem. The five packages stay five. `go.mod` does not change.
2. File bytes stream to a temporary file in the target directory **without** `Tree.op`. The write lock covers only the publish step: rename, `forget`, and the lookup of the parent number.
3. The temporary file has a random name with the prefix `.fs-relay-upload-`, is created with `O_EXCL`, and is removed on each failure. A mount can see it during the upload, so its name is evicted at the end. A server crash can leave it behind; say so in `SPEC.md`.
4. The publish step follows the rules of `rename`. A new file gets mode 0644 less the umask. A replaced file keeps the permission bits that it has at the publish step.
5. A target name that is a directory is refused. With `replace`, a target that is a link is replaced as a link; the server does not write through it.
6. The cookie value is an expiry time and an HMAC under the admin token with its own prefix, so a client signature is never a valid cookie. A server restart with the same admin token keeps the session. A new one ends it.
7. The cookie has `Secure` when the request came over TLS or has `X-Forwarded-Proto: https`.
8. The page sends a `Content-Security-Policy` with `default-src 'self'` and `frame-ancestors 'none'`. Scripts put file names in the page with `textContent` only.
9. A file name that is not valid UTF-8 does not survive JSON. The listing gives a percent-encoded link from the server for each file, so the download still works.

## Risks

| Risk | Answer |
|---|---|
| The page over plain HTTP sends the token in clear text | The same as a mount today. README says to use TLS on an untrusted network |
| A directory with a very large number of files needs a full scan for each page | Memory stays at one page. Accept the time cost |
| A mount writes the same file during an upload | The last one to finish wins, as with `rename` |
| `renameat2` without replace fails on some filesystems | Return the error. Do not fall back to a check and then a rename |

## Git Pin Points
- goal claimed: `3720fc4`
- goal first verification passed: `d2197ff`
- goal last verification passed: `8bba8f2`
