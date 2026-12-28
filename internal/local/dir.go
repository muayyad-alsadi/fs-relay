package local

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

const (
	maxDirCursors  = 1024
	dirCursorTTL   = 30 * time.Second
	direntOverhead = 96
	dirChunkMax    = 512
)

type dirCursor struct {
	f       *os.File
	ns      string
	ino     uint64
	client  string
	pending []wire.Dirent
	used    time.Time
}

func mkdir(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	return t.withW(func() (wire.Result, error) {
		rel, abs, err := child(t, p.Namespace, p.Inode, p.Name)
		if err != nil {
			return wire.Result{}, wrap("mkdir", err)
		}
		mode := os.FileMode(p.Mode & 0o777)
		if mode == 0 {
			mode = 0o755
		}
		if err := os.Mkdir(abs, mode); err != nil {
			return wire.Result{}, wrap("mkdir", err)
		}
		a, err := t.lstatAssign(p.Namespace, storedRel(rel, abs), abs)
		if err != nil {
			return wire.Result{}, wrap("mkdir", err)
		}
		return wire.Result{Attr: &a}, nil
	})
}

func readdir(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	return t.withR(func() (wire.Result, error) {
		if p.Cursor != "" {
			return nextPage(t, p)
		}
		return firstPage(t, p)
	})
}

func releasedir(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	if p.Cursor != "" {
		t.dropCursor(p.Cursor, p.Namespace, p.Inode, p.Client)
		return wire.Result{}, nil
	}
	return release(ctx, t, p)
}

func readdirs(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	if len(p.Inodes) == 0 || len(p.Inodes) > wire.MaxReads {
		return wire.Result{}, wire.ErrParams
	}
	return t.withR(func() (wire.Result, error) {
		return readDirBatch(ctx, t, p)
	})
}

func readDirBatch(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	remEntries := wire.MaxReaddirsEntries
	remBytes := wire.MaxReaddirsBytes
	listings := make([]wire.Listing, 0, len(p.Inodes))
	for _, ino := range p.Inodes {
		if err := ctx.Err(); err != nil {
			return wire.Result{}, err
		}
		if remEntries <= 0 || remBytes <= 0 {
			break
		}
		ents, used, ok := readFitDir(t, p.Namespace, ino, remEntries, remBytes)
		if !ok {
			continue
		}
		listings = append(listings, wire.Listing{Inode: ino, Entries: ents})
		remEntries -= len(ents)
		remBytes -= used
	}
	return wire.Result{Listings: listings}, nil
}

func readFitDir(t *Tree, ns string, ino uint64, maxEntries, maxBytes int) ([]wire.Dirent, int, bool) {
	f, rel, err := openDirInode(t, ns, ino)
	if err != nil {
		return nil, 0, false
	}
	defer f.Close()
	ents, _, used, more, err := readDirPage(t, f, ns, rel, nil, maxEntries, maxBytes)
	if err != nil || more || used > maxBytes {
		return nil, 0, false
	}
	return ents, used, true
}

func openDirInode(t *Tree, ns string, ino uint64) (*os.File, string, error) {
	rel, err := t.relOf(ns, ino)
	if err != nil {
		return nil, "", wrap("readdir", err)
	}
	abs, err := t.abs(ns, rel)
	if err != nil {
		return nil, "", wrap("readdir", err)
	}
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, "", wrap("readdir", err)
	}
	return f, rel, nil
}

func firstPage(t *Tree, p wire.Params) (wire.Result, error) {
	f, rel, err := openDirInode(t, p.Namespace, p.Inode)
	if err != nil {
		return wire.Result{}, err
	}
	cur := &dirCursor{f: f, ns: p.Namespace, ino: p.Inode, client: p.Client}
	return finishPage(t, cur, rel)
}

func nextPage(t *Tree, p wire.Params) (wire.Result, error) {
	cur, err := t.takeCursor(p.Cursor, p.Namespace, p.Inode, p.Client)
	if err != nil {
		return wire.Result{}, wrap("readdir", err)
	}
	rel, err := t.relOf(cur.ns, cur.ino)
	if err != nil {
		_ = cur.f.Close()
		return wire.Result{}, wrap("readdir", syscall.ESTALE)
	}
	return finishPage(t, cur, rel)
}

func finishPage(t *Tree, cur *dirCursor, rel string) (wire.Result, error) {
	maxEntries, maxBytes := t.dirLimits()
	ents, pending, _, more, err := readDirPage(t, cur.f, cur.ns, rel, cur.pending, maxEntries, maxBytes)
	if err != nil {
		_ = cur.f.Close()
		return wire.Result{}, err
	}
	if !more {
		_ = cur.f.Close()
		return wire.Result{Entries: ents}, nil
	}
	cur.pending = pending
	next := t.putCursor(cur)
	if next == "" {
		_ = cur.f.Close()
		return wire.Result{}, wrap("readdir", syscall.ESTALE)
	}
	return wire.Result{Entries: ents, Next: next}, nil
}

func entryBytes(name string) int {
	return direntOverhead + len(name)
}

func readDirPage(t *Tree, f *os.File, ns, rel string, pending []wire.Dirent, maxEntries, maxBytes int) ([]wire.Dirent, []wire.Dirent, int, bool, error) {
	out, rest, used := drainPending(pending, maxEntries, maxBytes)
	if len(rest) > 0 {
		return out, rest, used, true, nil
	}
	for len(out) < maxEntries && used < maxBytes {
		want := min(maxEntries-len(out)+1, dirChunkMax)
		infos, readErr := f.Readdir(want)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return nil, nil, 0, false, wrap("readdir", readErr)
		}
		var overflow []wire.Dirent
		var err error
		out, overflow, used, err = appendInfos(t, ns, rel, out, used, maxEntries, maxBytes, infos)
		if err != nil {
			return nil, nil, 0, false, err
		}
		if len(overflow) > 0 {
			return out, overflow, used, true, nil
		}
		if errors.Is(readErr, io.EOF) {
			return out, nil, used, false, nil
		}
	}
	return peekMore(t, f, ns, rel, out, used)
}

func drainPending(pending []wire.Dirent, maxEntries, maxBytes int) ([]wire.Dirent, []wire.Dirent, int) {
	var out []wire.Dirent
	used := 0
	for i, d := range pending {
		sz := entryBytes(d.Name)
		if len(out) > 0 && (len(out) >= maxEntries || used+sz > maxBytes) {
			return out, pending[i:], used
		}
		out = append(out, d)
		used += sz
	}
	return out, nil, used
}

func appendInfos(t *Tree, ns, rel string, out []wire.Dirent, used, maxEntries, maxBytes int, infos []os.FileInfo) ([]wire.Dirent, []wire.Dirent, int, error) {
	var overflow []wire.Dirent
	for _, info := range infos {
		d, err := direntFromInfo(t, ns, rel, info)
		if err != nil {
			return nil, nil, 0, err
		}
		sz := entryBytes(d.Name)
		if len(overflow) > 0 || (len(out) > 0 && (len(out) >= maxEntries || used+sz > maxBytes)) {
			overflow = append(overflow, d)
			continue
		}
		out = append(out, d)
		used += sz
	}
	return out, overflow, used, nil
}

func nextFileInfo(f *os.File) (os.FileInfo, bool, error) {
	for {
		infos, err := f.Readdir(1)
		if len(infos) > 0 {
			return infos[0], true, nil
		}
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, wrap("readdir", err)
		}
	}
}

func peekMore(t *Tree, f *os.File, ns, rel string, out []wire.Dirent, used int) ([]wire.Dirent, []wire.Dirent, int, bool, error) {
	info, ok, err := nextFileInfo(f)
	if err != nil || !ok {
		return out, nil, used, false, err
	}
	d, err := direntFromInfo(t, ns, rel, info)
	if err != nil {
		return nil, nil, 0, false, err
	}
	return out, []wire.Dirent{d}, used, true, nil
}

func direntFromInfo(t *Tree, ns, rel string, info os.FileInfo) (wire.Dirent, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return wire.Dirent{}, wrap("readdir", wire.ErrParams)
	}
	ino := t.assign(ns, childRel(rel, info.Name()))
	return wire.Dirent{Name: info.Name(), Attr: attrFrom(unixStat(st), ino)}, nil
}

func (t *Tree) dirLimits() (int, int) {
	entries, bytes := t.pageMax, t.pageBytes
	if entries <= 0 {
		entries = wire.MaxDirPage
	}
	if bytes <= 0 {
		bytes = wire.MaxDirPageBytes
	}
	return entries, bytes
}

func (t *Tree) cursorState() (time.Time, int, time.Duration) {
	now := time.Now()
	if t.now != nil {
		now = t.now()
	}
	capN, ttl := t.cursorCap, t.cursorTTL
	if capN <= 0 {
		capN = maxDirCursors
	}
	if ttl <= 0 {
		ttl = dirCursorTTL
	}
	return now, capN, ttl
}

func validCursorToken(tok string) bool {
	if len(tok) != 32 {
		return false
	}
	_, err := hex.DecodeString(tok)
	return err == nil
}

func (t *Tree) putCursor(cur *dirCursor) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	tok := hex.EncodeToString(raw[:])
	now, capN, ttl := t.cursorState()
	cur.used = now
	t.cmu.Lock()
	if t.reapClosed {
		t.cmu.Unlock()
		return ""
	}
	if t.cursors == nil {
		t.cursors = map[string]*dirCursor{}
	}
	evicted := t.sweepExpiredLocked(now, ttl)
	if len(t.cursors) >= capN {
		if old := t.evictOldestCursorLocked(); old != nil {
			evicted = append(evicted, old)
		}
	}
	t.cursors[tok] = cur
	t.startReaperLocked(ttl)
	t.cmu.Unlock()
	closeFiles(evicted)
	return tok
}

func (t *Tree) startReaperLocked(ttl time.Duration) {
	if t.reapStop != nil {
		return
	}
	stop := make(chan struct{})
	t.reapStop = stop
	interval := max(ttl/2, time.Millisecond)
	t.reapWG.Add(1)
	go t.reapLoop(stop, interval)
}

func (t *Tree) reapLoop(stop <-chan struct{}, interval time.Duration) {
	defer t.reapWG.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			now, _, ttl := t.cursorState()
			t.cmu.Lock()
			evicted := t.sweepExpiredLocked(now, ttl)
			t.cmu.Unlock()
			closeFiles(evicted)
		}
	}
}

func (t *Tree) takeCursor(tok, ns string, ino uint64, client string) (*dirCursor, error) {
	if !validCursorToken(tok) {
		return nil, syscall.EINVAL
	}
	now, _, ttl := t.cursorState()
	t.cmu.Lock()
	evicted := t.sweepExpiredLocked(now, ttl)
	cur, ok := t.cursors[tok]
	if !ok {
		t.cmu.Unlock()
		closeFiles(evicted)
		return nil, syscall.ESTALE
	}
	if cur.ns != ns || cur.ino != ino || cur.client != client {
		t.cmu.Unlock()
		closeFiles(evicted)
		return nil, syscall.EINVAL
	}
	delete(t.cursors, tok)
	t.cmu.Unlock()
	closeFiles(evicted)
	return cur, nil
}

func (t *Tree) dropCursor(tok, ns string, ino uint64, client string) {
	if !validCursorToken(tok) {
		return
	}
	t.cmu.Lock()
	cur, ok := t.cursors[tok]
	if ok && cur.ns == ns && cur.ino == ino && cur.client == client {
		delete(t.cursors, tok)
	} else {
		cur = nil
	}
	t.cmu.Unlock()
	if cur != nil {
		_ = cur.f.Close()
	}
}

func (t *Tree) dropClientCursors(ns, client string) {
	if client == "" {
		return
	}
	t.cmu.Lock()
	var dropped []*os.File
	for tok, cur := range t.cursors {
		if cur.ns == ns && cur.client == client {
			dropped = append(dropped, cur.f)
			delete(t.cursors, tok)
		}
	}
	t.cmu.Unlock()
	closeFiles(dropped)
}

func (t *Tree) closeCursors() error {
	t.cmu.Lock()
	t.reapClosed = true
	stop := t.reapStop
	t.reapStop = nil
	t.cmu.Unlock()
	if stop != nil {
		close(stop)
		t.reapWG.Wait()
	}
	t.cmu.Lock()
	cursors := t.cursors
	t.cursors = nil
	t.cmu.Unlock()
	var err error
	for _, cur := range cursors {
		err = errors.Join(err, cur.f.Close())
	}
	return err
}

func (t *Tree) sweepExpiredLocked(now time.Time, ttl time.Duration) []*os.File {
	var expired []*os.File
	for tok, cur := range t.cursors {
		if now.Sub(cur.used) >= ttl {
			expired = append(expired, cur.f)
			delete(t.cursors, tok)
		}
	}
	return expired
}

func (t *Tree) evictOldestCursorLocked() *os.File {
	var oldestTok string
	var oldest *dirCursor
	for tok, cur := range t.cursors {
		if oldest == nil || cur.used.Before(oldest.used) {
			oldestTok = tok
			oldest = cur
		}
	}
	if oldest == nil {
		return nil
	}
	delete(t.cursors, oldestTok)
	return oldest.f
}

func closeFiles(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

func childRel(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

func unlink(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	return remove(ctx, t, p, "unlink", unix.Unlink)
}

func rmdir(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	return remove(ctx, t, p, "rmdir", unix.Rmdir)
}

func remove(ctx context.Context, t *Tree, p wire.Params, op string, fn func(string) error) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	return t.withW(func() (wire.Result, error) {
		rel, abs, err := childKey(t, p.Namespace, p.Inode, p.Name)
		if err != nil {
			return wire.Result{}, wrap(op, err)
		}
		if err := fn(abs); err != nil {
			return wire.Result{}, wrap(op, err)
		}
		t.forget(p.Namespace, rel)
		return wire.Result{}, nil
	})
}

func rename(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	if p.Flags&^wire.RenameNoReplace != 0 {
		return wire.Result{}, syscall.EINVAL
	}
	return t.withW(func() (wire.Result, error) {
		oldRel, oldAbs, err := childKey(t, p.Namespace, p.Inode, p.Name)
		if err != nil {
			return wire.Result{}, wrap("rename", err)
		}
		newRel, newAbs, err := child(t, p.Namespace, p.NewInode, p.NewName)
		if err != nil {
			return wire.Result{}, wrap("rename", err)
		}
		if newRel == oldRel || strings.HasPrefix(newRel, oldRel+"/") {
			return wire.Result{}, wrap("rename", syscall.EINVAL)
		}
		dstRel := storedRel(newRel, newAbs)
		if err := renameAt(oldAbs, newAbs, p.Flags); err != nil {
			return wire.Result{}, err
		}
		finalRel := storedRel(newRel, newAbs)
		if dstRel != oldRel && dstRel != finalRel {
			t.forget(p.Namespace, dstRel)
		}
		t.shift(p.Namespace, oldRel, finalRel)
		return wire.Result{}, nil
	})
}

func symlink(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	if p.Target == "" {
		return wire.Result{}, wire.ErrParams
	}
	return t.withW(func() (wire.Result, error) {
		rel, abs, err := child(t, p.Namespace, p.Inode, p.Name)
		if err != nil {
			return wire.Result{}, wrap("symlink", err)
		}
		if err := os.Symlink(p.Target, abs); err != nil {
			return wire.Result{}, wrap("symlink", err)
		}
		a, err := statAttr(abs, t.assign(p.Namespace, storedRel(rel, abs)))
		if err != nil {
			return wire.Result{}, wrap("symlink", err)
		}
		return wire.Result{Attr: &a}, nil
	})
}

func readlink(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	return t.withR(func() (wire.Result, error) {
		rel, err := t.relOf(p.Namespace, p.Inode)
		if err != nil {
			return wire.Result{}, wrap("readlink", err)
		}
		abs, err := t.abs(p.Namespace, rel)
		if err != nil {
			return wire.Result{}, wrap("readlink", err)
		}
		target, err := os.Readlink(abs)
		if err != nil {
			return wire.Result{}, wrap("readlink", err)
		}
		return wire.Result{Target: target}, nil
	})
}

func opendir(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	return t.withW(func() (wire.Result, error) {
		rel, err := t.relOf(p.Namespace, p.Inode)
		if err != nil {
			return wire.Result{}, wrap("opendir", err)
		}
		abs, err := t.abs(p.Namespace, rel)
		if err != nil {
			return wire.Result{}, wrap("opendir", err)
		}
		var st unix.Stat_t
		if err := unix.Lstat(abs, &st); err != nil {
			return wire.Result{}, wrap("opendir", err)
		}
		if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			return wire.Result{}, wrap("opendir", syscall.ENOTDIR)
		}
		f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
		if err != nil {
			return wire.Result{}, wrap("opendir", err)
		}
		return wire.Result{Fh: t.add(f, p.Inode)}, nil
	})
}
