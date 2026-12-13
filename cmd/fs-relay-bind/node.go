package main

import (
	"context"
	"sync"
	"syscall"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

// caller is the mount's transport. HTTP posts and the websocket both implement it.
type caller interface {
	Call(ctx context.Context, method string, p wire.Params) (wire.Result, error)
	Releases() <-chan struct{}
}

// node is one protocol inode. Every method is one call.
type node struct {
	fs.Inode
	c         caller
	k         *kernel
	r         *client.Raw
	ino       uint64
	rawMin    int
	spliceMax int
	sf        *statfsCache

	mu    sync.Mutex
	attr  wire.Attr
	known bool
	gen   uint64 // k.epoch() when attr was learned
	dirty map[*handle]int64
}

var (
	_ fs.NodeGetattrer      = (*node)(nil)
	_ fs.NodeSetattrer      = (*node)(nil)
	_ fs.NodeLookuper       = (*node)(nil)
	_ fs.NodeOpendirHandler = (*node)(nil)
	_ fs.NodeMkdirer        = (*node)(nil)
	_ fs.NodeCreater        = (*node)(nil)
	_ fs.NodeUnlinker       = (*node)(nil)
	_ fs.NodeRmdirer        = (*node)(nil)
	_ fs.NodeRenamer        = (*node)(nil)
	_ fs.NodeSymlinker      = (*node)(nil)
	_ fs.NodeReadlinker     = (*node)(nil)
	_ fs.NodeOpener         = (*node)(nil)
	_ fs.NodeAccesser       = (*node)(nil)
	_ fs.NodeStatfser       = (*node)(nil)
	_ fs.NodeOnAdder        = (*node)(nil)
	_ fs.NodeOnForgetter    = (*node)(nil)
	_ fs.NodeCopyFileRanger = (*node)(nil)
)

func (n *node) OnAdd(context.Context) {
	if n.k != nil {
		n.k.track(n.ino, n.EmbeddedInode())
	}
}

func (n *node) OnForget() {
	if n.k != nil {
		n.k.untrack(n.ino)
	}
}

func (n *node) call(ctx context.Context, method string, p wire.Params) (wire.Result, syscall.Errno) {
	if p.Inode == 0 {
		p.Inode = n.ino
	}
	res, err := n.c.Call(ctx, method, p)
	return res, toErrno(err)
}

// callName marks name as this mount's before the call. A failure clears the mark.
// The matching eviction then leaves the name in place on this mount.
func (n *node) callName(ctx context.Context, method, name string, p wire.Params) (wire.Result, syscall.Errno) {
	if n.k != nil {
		n.k.own(n.ino, name)
	}
	res, errno := n.call(ctx, method, p)
	if errno != 0 && n.k != nil {
		n.k.disown(n.ino, name)
	}
	return res, errno
}

func (n *node) ownPlace() (uint64, string) {
	if n == nil || n.k == nil {
		return 0, ""
	}
	name, parent := n.Parent()
	if parent == nil || name == "" {
		return 0, ""
	}
	pn, ok := parent.Operations().(*node)
	if !ok {
		return 0, ""
	}
	n.k.own(pn.ino, name)
	return pn.ino, name
}

func (n *node) disownPlace(parent uint64, name string) {
	if n == nil || n.k == nil {
		return
	}
	n.k.disown(parent, name)
}

func (n *node) spawn(ctx context.Context, gen uint64, a wire.Attr, out *fuse.EntryOut) (*node, *fs.Inode) {
	ch := &node{c: n.c, k: n.k, r: n.r, ino: a.Ino, rawMin: n.rawMin, spliceMax: n.spliceMax, sf: n.sf}
	mode := a.Mode & syscall.S_IFMT
	ino := n.NewInode(ctx, ch, fs.StableAttr{Mode: mode, Ino: a.Ino})
	live, ok := ino.Operations().(*node)
	if !ok {
		live = ch
	}
	live.remember(gen, a)
	live.fill(&out.Attr, a)
	return live, ino
}

func (n *node) remember(gen uint64, a wire.Attr) {
	if gen != n.k.epoch() {
		return
	}
	n.mu.Lock()
	if gen == n.k.epoch() {
		n.attr = a
		n.known = true
		n.gen = gen
	}
	n.mu.Unlock()
}

func (n *node) forgetAttr() {
	n.mu.Lock()
	n.known = false
	n.mu.Unlock()
}

// cached returns the remembered attributes, unless a resync came after
// they were learned.
func (n *node) cached() (wire.Attr, bool) {
	gen := n.k.epoch()
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.attr, n.known && n.gen == gen
}

func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if h, ok := f.(*handle); ok {
		return h.getattr(ctx, out)
	}
	if a, ok := n.cached(); ok {
		n.fill(&out.Attr, a)
		return 0
	}
	gen := n.k.epoch()
	res, errno := n.call(ctx, wire.Getattr, wire.Params{})
	if errno != 0 {
		return errno
	}
	n.remember(gen, *res.Attr)
	n.fill(&out.Attr, *res.Attr)
	return 0
}

func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if h, ok := f.(*handle); ok {
		return h.setattr(ctx, in, out)
	}
	return n.setattr(ctx, in, out)
}

func (n *node) setattr(ctx context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if errno := n.drain(ctx); errno != 0 {
		return errno
	}
	parent, name := n.ownPlace()
	gen := n.k.epoch()
	res, errno := n.call(ctx, wire.Setattr, setattrParams(in))
	if errno != 0 {
		n.disownPlace(parent, name)
		return errno
	}
	n.remember(gen, *res.Attr)
	n.fill(&out.Attr, *res.Attr)
	return 0
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if child := n.GetChild(name); child != nil {
		if cn, ok := child.Operations().(*node); ok {
			if a, hit := cn.cached(); hit {
				cn.fill(&out.Attr, a)
				return child, 0
			}
		}
	}
	gen := n.k.epoch()
	res, errno := n.call(ctx, wire.Lookup, wire.Params{Name: name})
	if errno != 0 {
		return nil, errno
	}
	_, ino := n.spawn(ctx, gen, *res.Attr, out)
	return ino, 0
}

func (n *node) OpendirHandle(context.Context, uint32) (fs.FileHandle, uint32, syscall.Errno) {
	return &dirHandle{parent: n, c: n.c, ino: n.ino}, 0, 0
}

func (n *node) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	gen := n.k.epoch()
	res, errno := n.callName(ctx, wire.Mkdir, name, wire.Params{Name: name, Mode: mode})
	if errno != 0 {
		return nil, errno
	}
	_, ino := n.spawn(ctx, gen, *res.Attr, out)
	return ino, 0
}

func (n *node) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	gen := n.k.epoch()
	res, errno := n.callName(ctx, wire.Create, name, wire.Params{Name: name, Mode: mode, Flags: wire.OpenToWire(flags)})
	if errno != 0 {
		return nil, nil, 0, errno
	}
	ch, ino := n.spawn(ctx, gen, *res.Attr, out)
	h := &handle{c: n.c, n: ch, fh: res.Fh, ino: ch.ino}
	return ino, h, fuse.FOPEN_DIRECT_IO, 0
}

func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	_, errno := n.call(ctx, wire.Unlink, wire.Params{Name: name})
	return errno
}

func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	_, errno := n.call(ctx, wire.Rmdir, wire.Params{Name: name})
	return errno
}

func (n *node) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	parent, ok := newParent.(*node)
	if !ok {
		return syscall.EXDEV
	}
	_, errno := n.call(ctx, wire.Rename, wire.Params{
		NewInode: parent.ino, Name: name, NewName: newName, Flags: wire.RenameToWire(flags),
	})
	return errno
}

func (n *node) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	gen := n.k.epoch()
	res, errno := n.callName(ctx, wire.Symlink, name, wire.Params{Name: name, Target: target})
	if errno != 0 {
		return nil, errno
	}
	_, ino := n.spawn(ctx, gen, *res.Attr, out)
	return ino, 0
}

func (n *node) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	res, errno := n.call(ctx, wire.Readlink, wire.Params{})
	if errno != 0 {
		return nil, errno
	}
	return []byte(res.Target), 0
}

func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if readOnly(flags) {
		return &handle{c: n.c, n: n, ino: n.ino, local: true}, fuse.FOPEN_KEEP_CACHE, 0
	}
	res, errno := n.call(ctx, wire.Open, wire.Params{Flags: wire.OpenToWire(flags)})
	if errno != 0 {
		return nil, 0, errno
	}
	return &handle{c: n.c, n: n, fh: res.Fh, ino: n.ino}, fuse.FOPEN_DIRECT_IO, 0
}

func readOnly(flags uint32) bool {
	return flags&syscall.O_ACCMODE == syscall.O_RDONLY && flags&syscall.O_TRUNC == 0
}

func (n *node) CopyFileRange(ctx context.Context, fhIn fs.FileHandle, offIn uint64, out *fs.Inode, fhOut fs.FileHandle, offOut, length, flags uint64) (uint32, syscall.Errno) {
	hin, inOK := fhIn.(*handle)
	hout, outOK := fhOut.(*handle)
	dst, dstOK := out.Operations().(*node)
	if !inOK || !outOK || !dstOK || hout.fh == 0 {
		return 0, syscall.EBADF
	}
	if errno := n.drain(ctx); errno != 0 {
		return 0, errno
	}
	if errno := dst.drain(ctx); errno != 0 {
		return 0, errno
	}
	parent, place := dst.ownPlace()
	res, errno := n.call(ctx, wire.CopyFileRange, wire.Params{
		Inode: hin.ino, Fh: hin.fh, Offset: int64(offIn), Size: length,
		Flags: uint32(flags), FhOut: hout.fh, OffsetOut: int64(offOut),
	})
	if errno != 0 {
		dst.disownPlace(parent, place)
		return 0, errno
	}
	dst.forgetAttr()
	if n.k != nil {
		n.k.forgetIno(dst.ino)
	}
	return res.Written, 0
}

func (n *node) Access(ctx context.Context, mask uint32) syscall.Errno {
	_, errno := n.call(ctx, wire.Access, wire.Params{Mask: mask})
	return errno
}

func (n *node) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	if statfsTTL > 0 && n.sf.fresh(out) {
		return 0
	}
	res, errno := n.call(ctx, wire.Statfs, wire.Params{})
	if errno != 0 {
		return errno
	}
	out.Blocks = res.Stat.Blocks
	out.Bfree = res.Stat.Bfree
	out.Bavail = res.Stat.Bavail
	out.Files = res.Stat.Files
	out.Ffree = res.Stat.Ffree
	out.Bsize = res.Stat.Bsize
	out.NameLen = res.Stat.NameLen
	out.Frsize = res.Stat.Frsize
	if statfsTTL > 0 {
		n.sf.store(out)
	}
	return 0
}

func fillAttr(out *fuse.Attr, a wire.Attr) {
	out.Ino = a.Ino
	out.Size = a.Size
	out.Blocks = (a.Size + 511) / 512
	out.Mode = a.Mode
	out.Nlink = a.Nlink
	if out.Nlink == 0 {
		out.Nlink = 1
	}
	out.Uid = a.Uid
	out.Gid = a.Gid
	out.Atime, out.Atimensec = splitTime(a.Atime)
	out.Mtime, out.Mtimensec = splitTime(a.Mtime)
	out.Ctime, out.Ctimensec = splitTime(a.Ctime)
}

func splitTime(ns int64) (uint64, uint32) {
	if ns < 0 {
		return 0, 0
	}
	return uint64(ns / 1e9), uint32(ns % 1e9)
}

func setattrParams(in *fuse.SetAttrIn) wire.Params {
	p := wire.Params{Valid: in.Valid, Mode: in.Mode, Size: in.Size, UID: in.Uid, GID: in.Gid}
	p.Atime = int64(in.Atime)*1e9 + int64(in.Atimensec)
	p.Mtime = int64(in.Mtime)*1e9 + int64(in.Mtimensec)
	if fh, ok := in.GetFh(); ok {
		p.Fh = fh
	}
	return p
}

// statfsCache holds the last STATFS answer, shared by every node of one mount.
type statfsCache struct {
	mu  sync.Mutex
	at  time.Time
	out fuse.StatfsOut
	now func() time.Time
}

// newRoot builds the root node of a mount.
func newRoot(c caller, k *kernel) *node {
	return &node{c: c, k: k, ino: 1, sf: &statfsCache{now: time.Now}}
}

// fresh copies the last answer into out when it is younger than statfsTTL.
func (s *statfsCache) fresh(out *fuse.StatfsOut) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.at.IsZero() || s.now().Sub(s.at) >= statfsTTL {
		return false
	}
	*out = s.out
	return true
}

// store remembers out as the answer to reuse.
func (s *statfsCache) store(out *fuse.StatfsOut) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.at, s.out = s.now(), *out
	s.mu.Unlock()
}
