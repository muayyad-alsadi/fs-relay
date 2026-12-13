// Package wire is the FlatBuffers contract shared by the server and the mount.
// It does not speak HTTP, FUSE, or the filesystem.
package wire

import (
	"errors"
	"fmt"
	"io"
	"time"
)

// ContentType is the only body type the server accepts.
const ContentType = "application/x-flatbuffers"

// TokenHeader carries the shared secret. TokenScheme is the word in front of it.
const (
	TokenHeader = "Authorization"
	TokenScheme = "Bearer"
)

// Limits from SPEC: a namespace is bounded, and one FUSE write is one POST.
const (
	MaxNamespace = 255
	MaxWrite     = 1 << 20
	MaxBody      = MaxWrite + 64*1024
	// MaxReply bounds one reply that the mount reads. MaxBody guards the
	// server against large requests; it is not a reply limit. The mount trusts
	// its server, so this bound only stops a corrupt length from taking all
	// memory. A listing of ten million names fits.
	MaxReply = 1 << 30
	// MaxCopy bounds one copyfilerange. Written is a uint32, so the count fits.
	MaxCopy = 1 << 30
	// MaxReads and MaxPrefetch bound one reads call: a window of small files.
	MaxReads    = 32
	MaxPrefetch = 64 << 10
	// MaxPathVector and MaxPathBytes bound a decoded vector of paths: four
	// times the distinct paths a resolve accepts, so duplicates still reach
	// the handler, and a path of up to 4096 bytes each. Entries of a vector
	// may share one string on the wire, so the decoder checks both.
	MaxPathVector = 128
	MaxPathBytes  = MaxPathVector * 4096
	// Heartbeat is how often a live stream is touched so a quiet peer is noticed.
	Heartbeat = 2 * time.Second
	// MissedHeartbeats is how many intervals a mount waits before the stream is stalled.
	MissedHeartbeats = 3
	// Stall is MissedHeartbeats intervals with nothing received.
	Stall = Heartbeat * MissedHeartbeats
)

// Pagination and prefetch batch budgets enforced on the server.
const (
	// MaxReadBatch bounds the inode count in one reads call; MaxWrite bounds its bytes.
	MaxReadBatch = 256
	// MaxDirPage and MaxDirPageBytes bound one readdir page. Larger directories return Next.
	MaxDirPage      = 2048
	MaxDirPageBytes = 512 << 10
	// MaxReaddirsEntries and MaxReaddirsBytes bound one readdirs prefetch batch.
	MaxReaddirsEntries = 2048
	MaxReaddirsBytes   = 512 << 10
)

// Method names are the go-fuse methods, lowercased.
const (
	Lookup = "lookup"
	// Resolve turns relative paths into inodes in one call. It is for
	// path-based clients, such as the libfuse 2 high-level API, older Python
	// bindings like fusepy, and FSKit. fs-relay-bind is inode-based and uses
	// lookup.
	Resolve       = "resolve"
	Getattr       = "getattr"
	Setattr       = "setattr"
	Access        = "access"
	Statfs        = "statfs"
	Mkdir         = "mkdir"
	Create        = "create"
	Open          = "open"
	Read          = "read"
	Reads         = "reads"
	Readdirs      = "readdirs"
	Write         = "write"
	Flush         = "flush"
	Fsync         = "fsync"
	Release       = "release"
	Opendir       = "opendir"
	Readdir       = "readdir"
	Releasedir    = "releasedir"
	Unlink        = "unlink"
	Rmdir         = "rmdir"
	Rename        = "rename"
	Symlink       = "symlink"
	Readlink      = "readlink"
	Join          = "join"
	CopyFileRange = "copyfilerange"
	Getlk         = "getlk"
	Setlk         = "setlk"
	Setlkw        = "setlkw"
)

// Lock types mirror Linux F_RDLCK, F_WRLCK and F_UNLCK.
const (
	LockRead   uint32 = 0
	LockWrite  uint32 = 1
	LockUnlock uint32 = 2
)

// FlagFlock marks a whole-file flock request instead of a byte range.
const FlagFlock uint32 = 1 << 0

// Setattr bits match Linux FUSE FATTR_* so the mount can pass Valid through.
const (
	SetMode     uint32 = 1 << 0
	SetUID      uint32 = 1 << 1
	SetGID      uint32 = 1 << 2
	SetSize     uint32 = 1 << 3
	SetAtime    uint32 = 1 << 4
	SetMtime    uint32 = 1 << 5
	SetFH       uint32 = 1 << 6
	SetAtimeNow uint32 = 1 << 7
	SetMtimeNow uint32 = 1 << 8
)

// Protocol errors. A filesystem failure is a syscall.Errno, not one of these.
var (
	ErrParams  = errors.New("bad params")
	ErrUnknown = errors.New("unknown method")
)

// Request is one call. ID is set on the websocket, where many calls share a socket.
// A POST omits it; the HTTP exchange is the correlation there.
type Request struct {
	ID     uint64
	Method string
	Params Params
}

// Params carries the kernel arguments plus the namespace.
// A setattr to zero still works because Valid says which fields count.
type Params struct {
	Namespace string
	Inode     uint64
	NewInode  uint64
	Name      string
	NewName   string
	Fh        uint64
	Mode      uint32
	Flags     uint32
	Valid     uint32
	Mask      uint32
	Offset    int64
	Size      uint64
	Atime     int64
	Mtime     int64
	UID       uint32
	GID       uint32
	Target    string
	Data      []byte
	Inodes    []uint64
	Client    string
	FhOut     uint64
	OffsetOut int64
	Owner     uint64
	Pid       uint32
	Lock      uint32
	// Paths and WithParents are for resolve. Paths are relative, with no
	// leading or trailing slash. WithParents also returns existing ancestors.
	Paths       []string
	WithParents bool
	// Cursor resumes a paged readdir or closes an active cursor on releasedir.
	Cursor string
}

// Blob is one whole small file returned by reads.
type Blob struct {
	Inode uint64
	Data  []byte
}

// Change is one name another mount must drop from its kernel cache.
// The zero Change is a resync: see IsResync.
type Change struct {
	Parent    uint64
	Name      string
	Coalesced bool
}

// IsResync reports a resync. A client emits it after its event stream
// restarts, because changes made while the stream was down may be lost. The
// mount then drops every cache that only a change can clear. No inode is 0,
// so the server never sends this value.
func (c Change) IsResync() bool { return c.Parent == 0 }

// Result is the success body. Empty strings and empty byte vectors are absent.
// Numeric fields are present, including zero.
type Result struct {
	Attr     *Attr
	Entries  []Dirent
	Fh       uint64
	Data     []byte
	Target   string
	Stat     *FSStat
	Written  uint32
	Blobs    []Blob
	Listings []Listing
	Lock     *Lock
	// Paths, Inodes and NotFound answer resolve. Paths and Inodes are parallel
	// and sorted in byte order. NotFound holds the shortest missing prefixes.
	Paths    []string
	Inodes   []uint64
	NotFound []string
	// Next is an opaque cursor when more readdir pages follow, or empty when done.
	Next string
}

// Lock is the answer to getlk. A free range reports Type F_UNLCK.
type Lock struct {
	Type  uint32
	Start uint64
	End   uint64
	Pid   uint32
}

// Listing is one directory returned by readdirs.
type Listing struct {
	Inode   uint64
	Entries []Dirent
}

// Attr is the protocol inode's attributes. Ino is the server's number, not st_ino.
type Attr struct {
	Ino   uint64
	Mode  uint32
	Size  uint64
	Nlink uint32
	Uid   uint32
	Gid   uint32
	Atime int64
	Mtime int64
	Ctime int64
}

// Dirent is one name from readdir, with the attributes a lookup would return.
// Ino is assigned on this listing if it was new.
type Dirent struct {
	Name string
	Attr
}

// FSStat is the namespace filesystem.
type FSStat struct {
	Blocks  uint64
	Bfree   uint64
	Bavail  uint64
	Files   uint64
	Ffree   uint64
	Bsize   uint32
	NameLen uint32
	Frsize  uint32
}

// Error is the failure body. Code is a Linux errno on a filesystem call,
// and the HTTP status when the request is refused before a call.
type Error struct {
	Code    uint32 `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// ErrTokenShort is a secret shorter than eight characters.
var ErrTokenShort = errors.New("token must be at least 8 characters")

// ErrTokenChars is a secret outside the URL-safe alphabet.
var ErrTokenChars = errors.New("token may contain only letters, digits, hyphens, and underscores")

// CheckToken accepts a secret of at least eight characters. The alphabet is
// letters, digits, hyphen, and underscore, so the value needs no encoding in
// a header. The comparison is case-sensitive.
func CheckToken(token string) error {
	if len(token) < 8 {
		return ErrTokenShort
	}
	if !urlSafe(token) {
		return ErrTokenChars
	}
	return nil
}

// CheckNS accepts a namespace of [A-Za-z0-9_-], at most MaxNamespace bytes.
func CheckNS(ns string) error {
	if ns == "" || len(ns) > MaxNamespace || !urlSafe(ns) {
		return ErrParams
	}
	return nil
}

func urlSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

// MarshalRequest encodes one POST. The body has no id.
func MarshalRequest(method string, p Params) ([]byte, error) {
	return marshalCall(0, method, p)
}

// MarshalCall encodes one websocket call. id is the caller's correlation number.
func MarshalCall(id uint64, method string, p Params) ([]byte, error) {
	if id == 0 {
		return nil, fmt.Errorf("marshal %s: %w", method, ErrParams)
	}
	return marshalCall(id, method, p)
}

func marshalCall(id uint64, method string, p Params) ([]byte, error) {
	b, err := encodeFB(fbMsg{ID: id, Method: method, Params: &p})
	if err != nil {
		return nil, fmt.Errorf("marshal %s: %w", method, err)
	}
	return b, nil
}

// DecodeRequest reads one call from a stream.
func DecodeRequest(r io.Reader) (Request, error) {
	b, err := io.ReadAll(io.LimitReader(r, MaxBody+1))
	if err != nil {
		return Request{}, err
	}
	return DecodeRequestBuffer(b)
}

// DecodeRequestBuffer decodes a call that is already in memory.
// The websocket reader has already copied the frame once.
func DecodeRequestBuffer(b []byte) (Request, error) {
	if len(b) > MaxBody {
		return Request{}, ErrParams
	}
	return decodeFBRequest(b)
}

// MarshalResult encodes a success envelope.
func MarshalResult(res Result) ([]byte, error) {
	return encodeFB(fbMsg{Result: &res})
}

// MarshalCallError encodes a filesystem failure envelope.
func MarshalCallError(e Error) ([]byte, error) {
	return encodeFB(fbMsg{Err: &e})
}

// DecodeResponse returns the result, or an *Error when the envelope failed.
func DecodeResponse(b []byte) (Result, error) {
	rp, err := decodeFBReply(b)
	if err != nil {
		return Result{}, fmt.Errorf("response: %w", err)
	}
	if rp.Err != nil {
		return Result{}, rp.Err
	}
	if rp.Result == nil {
		return Result{}, fmt.Errorf("response: empty")
	}
	return *rp.Result, nil
}

// Reply is one websocket message for a call id.
// Client is set on the first message, which has no call id.
type Reply struct {
	ID      uint64
	Client  string
	Result  *Result
	Err     *Error
	Fault   string
	Evict   *Change
	Release string
}

// MarshalReply encodes a successful websocket reply.
func MarshalReply(id uint64, res Result) ([]byte, error) {
	return encodeFB(fbMsg{ID: id, Result: &res})
}

// MarshalReplyError encodes a filesystem failure on the websocket.
func MarshalReplyError(id uint64, e Error) ([]byte, error) {
	return encodeFB(fbMsg{ID: id, Err: &e})
}

// MarshalFault encodes a failure that is not an errno. The mount treats it as a transport error.
func MarshalFault(id uint64, message string) ([]byte, error) {
	return encodeFB(fbMsg{ID: id, Fault: message})
}

// DecodeReply reads one websocket reply.
func DecodeReply(b []byte) (Reply, error) {
	return decodeFBReply(b)
}

// Pub is one event on the join stream.
type Pub struct {
	Client  string
	Evict   *Change
	Release string
}

// MarshalPub encodes one join event. The stream frames it with WriteFrame.
func MarshalPub(p Pub) ([]byte, error) {
	return encodeFB(fbMsg{Client: p.Client, Evict: p.Evict, Release: p.Release})
}

// DecodePub reads one join event.
func DecodePub(b []byte) (Pub, error) {
	return decodeFBPub(b)
}

// MarshalPush encodes one websocket push. It has no call id.
func MarshalPush(c Change) ([]byte, error) {
	return encodeFB(fbMsg{Evict: &c})
}

// MarshalRelease encodes a lock-release push with no call id.
func MarshalRelease(id string) ([]byte, error) {
	return encodeFB(fbMsg{Release: id})
}
