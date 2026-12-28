package main

import (
	"context"
	"sync"
	"syscall"

	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
)

type handle struct {
	c     caller
	n     *node
	fh    uint64
	ino   uint64
	local bool
	wb    pending

	omu      sync.Mutex
	owners   map[uint64]struct{}
	closed   bool
	inflight sync.WaitGroup
}

var (
	_ fs.FileReader    = (*handle)(nil)
	_ fs.FileWriter    = (*handle)(nil)
	_ fs.FileFlusher   = (*handle)(nil)
	_ fs.FileFsyncer   = (*handle)(nil)
	_ fs.FileReleaser  = (*handle)(nil)
	_ fs.FileGetattrer = (*handle)(nil)
	_ fs.FileSetattrer = (*handle)(nil)
)

func (h *handle) call(ctx context.Context, method string, p wire.Params) (wire.Result, syscall.Errno) {
	if h.fh != 0 {
		p.Fh = h.fh
	}
	if p.Inode == 0 {
		p.Inode = h.ino
	}
	res, err := h.c.Call(ctx, method, p)
	return res, toErrno(err)
}

func (h *handle) readLocal(off int64, n int) (fuse.ReadResult, bool) {
	if !h.local || h.n == nil {
		return nil, false
	}
	if a, ok := h.n.cached(); ok && a.Size == 0 {
		return fuse.ReadResultData(nil), true
	}
	if h.n.k == nil {
		return nil, false
	}
	b, ok := h.n.k.blob(h.ino, off, n)
	if !ok {
		return nil, false
	}
	return fuse.ReadResultData(b), true
}

func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if h.n != nil {
		if errno := h.n.drain(ctx); errno != 0 {
			return nil, errno
		}
		if err := ctx.Err(); err != nil {
			return nil, toErrno(err)
		}
	}
	if res, ok := h.readLocal(off, len(dest)); ok {
		return res, 0
	}
	min, max := h.rawWindow()
	switch route(false, len(dest), min, max, h.spliceMax()) {
	case viaRawPipe:
		if res, errno, ok := h.readPipe(ctx, dest, off); ok {
			return res, errno
		}
	case viaRawBuf:
		if res, errno, ok := h.readBuf(ctx, dest, off); ok {
			return res, errno
		}
	}
	res, errno := h.call(ctx, wire.Read, wire.Params{Offset: off, Size: uint64(len(dest))})
	if errno != 0 {
		return nil, errno
	}
	return fuse.ReadResultData(res.Data), 0
}

func (h *handle) Flush(ctx context.Context) syscall.Errno {
	h.wb.mu.Lock()
	defer h.wb.mu.Unlock()
	return h.takeErr()
}

func (h *handle) Fsync(ctx context.Context, _ uint32) syscall.Errno {
	h.wb.mu.Lock()
	errno := h.flushLocked(ctx)
	sticky := h.takeErr()
	h.wb.mu.Unlock()
	if errno != 0 {
		return errno
	}
	if sticky != 0 {
		return sticky
	}
	if h.local || h.fh == 0 {
		return 0
	}
	_, errno = h.call(ctx, wire.Fsync, wire.Params{})
	return errno
}

func (h *handle) Release(ctx context.Context) syscall.Errno {
	h.markClosed()
	h.inflight.Wait()
	h.wb.mu.Lock()
	sticky := h.takeErr()
	off := h.wb.off
	var data []byte
	if len(h.wb.buf) > 0 {
		data = append([]byte(nil), h.wb.buf...)
		h.wb.buf = h.wb.buf[:0]
	}
	h.clearDirty()
	h.wb.mu.Unlock()
	h.releaseBuf()
	if h.fh == 0 {
		errno := h.releaseOwners(ctx)
		if sticky != 0 {
			return sticky
		}
		return errno
	}
	parent, name := uint64(0), ""
	if len(data) > 0 && h.n != nil {
		parent, name = h.n.ownPlace()
	}
	_, errno := h.call(ctx, wire.Release, wire.Params{Inode: h.ino, Offset: off, Data: data})
	if errno != 0 && h.n != nil {
		h.n.disownPlace(parent, name)
	}
	if sticky != 0 {
		return sticky
	}
	return errno
}

func (h *handle) getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	var gen uint64
	if h.n != nil {
		if a, ok := h.n.cached(); ok {
			h.n.fill(&out.Attr, a)
			return 0
		}
		gen = h.n.k.epoch()
	}
	res, errno := h.call(ctx, wire.Getattr, wire.Params{})
	if errno != 0 {
		return errno
	}
	if h.n != nil {
		h.n.remember(gen, *res.Attr)
		h.n.fill(&out.Attr, *res.Attr)
		return 0
	}
	fillAttr(&out.Attr, *res.Attr)
	return 0
}

func (h *handle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	return h.getattr(ctx, out)
}

func (h *handle) setattr(ctx context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if h.n != nil {
		if errno := h.n.drain(ctx); errno != 0 {
			return errno
		}
	}
	p := setattrParams(in)
	parent, name := uint64(0), ""
	var gen uint64
	if h.n != nil {
		parent, name = h.n.ownPlace()
		gen = h.n.k.epoch()
	}
	res, errno := h.call(ctx, wire.Setattr, p)
	if errno != 0 {
		if h.n != nil {
			h.n.disownPlace(parent, name)
		}
		return errno
	}
	if h.n != nil {
		h.n.remember(gen, *res.Attr)
		h.n.fill(&out.Attr, *res.Attr)
		return 0
	}
	fillAttr(&out.Attr, *res.Attr)
	return 0
}

func (h *handle) Setattr(ctx context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	return h.setattr(ctx, in, out)
}

// dirHandle lists a directory. go-fuse only reads the handle, so the
// listing has to come from Readdirent. A handle that only releases
// makes the kernel see an empty directory.
type dirHandle struct {
	parent *node
	c      caller
	ino    uint64
	gen    uint64
	ents   []fuse.DirEntry
	attrs  map[string]wire.Attr
	i      int
	next   string
	err    syscall.Errno
	paged  bool
	loaded bool
}

var (
	_ fs.FileReaddirenter = (*dirHandle)(nil)
	_ fs.FileLookuper     = (*dirHandle)(nil)
	_ fs.FileReleasedirer = (*dirHandle)(nil)
	_ fs.FileSeekdirer    = (*dirHandle)(nil)
)

func (d *dirHandle) Readdirent(ctx context.Context) (*fuse.DirEntry, syscall.Errno) {
	if d.err != 0 {
		return nil, d.err
	}
	if !d.loaded {
		if errno := d.load(ctx); errno != 0 {
			return nil, errno
		}
	}
	for d.i >= len(d.ents) {
		if d.next == "" {
			return nil, 0
		}
		if errno := d.loadNext(ctx); errno != 0 {
			return nil, errno
		}
	}
	de := d.ents[d.i]
	d.i++
	return &de, 0
}

func (d *dirHandle) load(ctx context.Context) syscall.Errno {
	var gen uint64
	if d.parent != nil && d.parent.k != nil {
		gen = d.parent.k.epoch()
		if ents, ok := d.parent.k.dir(d.ino); ok {
			d.store(gen, ents, "")
			d.prefetch(ctx, ents)
			d.prefetchDirs(ctx, ents)
			return 0
		}
	}
	res, err := d.c.Call(ctx, wire.Readdir, wire.Params{Inode: d.ino})
	if err != nil {
		return toErrno(err)
	}
	d.store(gen, res.Entries, res.Next)
	if res.Next == "" {
		d.prefetch(ctx, res.Entries)
		d.prefetchDirs(ctx, res.Entries)
	}
	return 0
}

func (d *dirHandle) loadNext(ctx context.Context) syscall.Errno {
	res, err := d.c.Call(ctx, wire.Readdir, wire.Params{Inode: d.ino, Cursor: d.next})
	if err != nil {
		d.err = toErrno(err)
		return d.err
	}
	d.store(d.gen, res.Entries, res.Next)
	return 0
}

func (d *dirHandle) store(gen uint64, entries []wire.Dirent, next string) {
	d.gen = gen
	d.i = 0
	d.next = next
	if next != "" {
		d.paged = true
	}
	d.ents = make([]fuse.DirEntry, len(entries))
	d.attrs = make(map[string]wire.Attr, len(entries))
	for i, e := range entries {
		d.ents[i] = fuse.DirEntry{Mode: e.Mode, Name: e.Name, Ino: e.Ino}
		d.attrs[e.Name] = e.Attr
	}
	d.loaded = true
}

func (d *dirHandle) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	a, ok := d.attrs[name]
	if !ok {
		return d.parent.Lookup(ctx, name, out)
	}
	if child := d.parent.GetChild(name); child != nil {
		if cn, ok := child.Operations().(*node); ok {
			cn.remember(d.gen, a)
			cn.fill(&out.Attr, a)
		} else {
			fillAttr(&out.Attr, a)
		}
		return child, 0
	}
	_, ino := d.parent.spawn(ctx, d.gen, a, out)
	return ino, 0
}

func (d *dirHandle) Seekdir(ctx context.Context, off uint64) syscall.Errno {
	if off != 0 {
		return syscall.ENOTSUP
	}
	d.err = 0
	if d.paged {
		d.closeCursor(ctx)
		d.loaded = false
		d.paged = false
	}
	d.i = 0
	return 0
}

func (d *dirHandle) Releasedir(ctx context.Context, _ uint32) {
	d.closeCursor(ctx)
}

func (d *dirHandle) closeCursor(ctx context.Context) {
	if d.next == "" {
		return
	}
	cur := d.next
	d.next = ""
	_, _ = d.c.Call(ctx, wire.Releasedir, wire.Params{Inode: d.ino, Cursor: cur})
}

// addOwner remembers a kernel owner that locked through this handle. A
// read-only handle has no server fh, so its close drops exactly these owners
// instead of every lock the mount holds on the inode.
// markClosed stops new grants. Release then waits for the ones in flight, so
// no grant can land after the release that follows.
func (h *handle) markClosed() {
	h.omu.Lock()
	h.closed = true
	h.omu.Unlock()
}

// beginOp registers a lock grant that is in flight. It fails once Release has
// started. The caller must call endOp when the call returns.
func (h *handle) beginOp() bool {
	h.omu.Lock()
	defer h.omu.Unlock()
	if h.closed {
		return false
	}
	h.inflight.Add(1)
	return true
}

func (h *handle) endOp() {
	h.inflight.Done()
}

func (h *handle) addOwner(owner uint64) {
	h.omu.Lock()
	if h.owners == nil {
		h.owners = map[uint64]struct{}{}
	}
	h.owners[owner] = struct{}{}
	h.omu.Unlock()
}

func (h *handle) takeOwners() []uint64 {
	h.omu.Lock()
	owners := make([]uint64, 0, len(h.owners))
	for owner := range h.owners {
		owners = append(owners, owner)
	}
	h.owners = nil
	h.omu.Unlock()
	return owners
}

func (h *handle) releaseOwners(ctx context.Context) syscall.Errno {
	owners := h.takeOwners()
	var first syscall.Errno
	for _, owner := range owners {
		_, errno := h.call(ctx, wire.Release, wire.Params{Inode: h.ino, Owner: owner})
		if errno != 0 && first == 0 {
			first = errno
		}
	}
	return first
}
