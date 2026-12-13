package main

import (
	"context"
	"syscall"
	"testing"

	"fs-relay/internal/wire"
)

func TestBlobDroppedWithTheName(t *testing.T) {
	k := newKernel()
	k.rememberBlob(0, 1, "a", 7, []byte("hi"))
	got, ok := k.blob(7, 0, 8)
	if !ok || string(got) != "hi" {
		t.Fatalf("blob %q %v", got, ok)
	}
	k.forgetName(1, "a")
	if _, ok := k.blob(7, 0, 8); ok {
		t.Fatal("blob survived the name")
	}
}

func TestOwnNameIsConsumedOnce(t *testing.T) {
	k := newKernel()
	k.own(1, "a")
	k.own(1, "a")
	if !k.take(1, "a") || !k.take(1, "a") || k.take(1, "a") {
		t.Fatal("own count")
	}
	k.own(1, "a")
	k.disown(1, "a")
	if k.take(1, "a") {
		t.Fatal("disown left a mark")
	}
	k.rememberDir(0, 4, []wire.Dirent{{Name: "a"}})
	k.drop(wire.Change{Parent: 4, Name: "a"})
	if _, ok := k.dir(4); ok {
		t.Fatal("listing survived an eviction of its directory")
	}
}

func TestBlobStopsAtTheCap(t *testing.T) {
	k := newKernel()
	k.held = maxHeld
	k.rememberBlob(0, 1, "a", 7, []byte("hi"))
	if _, ok := k.blob(7, 0, 1); ok {
		t.Fatal("stored past the cap")
	}
}

func TestResyncDropsPrefetch(t *testing.T) {
	k := newKernel()
	k.rememberBlob(0, 1, "a", 7, []byte("hi"))
	k.rememberDir(0, 4, []wire.Dirent{{Name: "a"}})
	k.drop(wire.Change{})
	if _, ok := k.blob(7, 0, 8); ok {
		t.Fatal("blob survived a resync")
	}
	if _, ok := k.dir(4); ok {
		t.Fatal("listing survived a resync")
	}
	k.rememberBlob(k.epoch(), 1, "b", 8, []byte("ok"))
	if got, ok := k.blob(8, 0, 8); !ok || string(got) != "ok" || k.held != 2 {
		t.Fatalf("after resync: blob %q %v, held %d", got, ok, k.held)
	}
}

func TestResyncRefusesOlderFetch(t *testing.T) {
	k := newKernel()
	n := &node{k: k, ino: 5}
	gen := k.epoch()
	n.remember(gen, wire.Attr{Ino: 5, Size: 1})
	k.drop(wire.Change{})
	k.rememberBlob(gen, 1, "a", 7, []byte("old"))
	k.rememberDir(gen, 4, []wire.Dirent{{Name: "a"}})
	n.remember(gen, wire.Attr{Ino: 5, Size: 2})
	if _, ok := k.blob(7, 0, 8); ok {
		t.Fatal("a body fetched before the resync was kept")
	}
	if _, ok := k.dir(4); ok {
		t.Fatal("a listing fetched before the resync was kept")
	}
	if _, ok := n.cached(); ok {
		t.Fatal("attributes learned before the resync were kept")
	}
	n.remember(k.epoch(), wire.Attr{Ino: 5, Size: 3})
	if got, ok := n.cached(); !ok || got.Size != 3 {
		t.Fatalf("after resync: cached %v %v, want size 3", got, ok)
	}
}

func TestBlobLRUEvictionAndWhoCleanup(t *testing.T) {
	k := newKernel()
	k.bodyCap = 6
	k.rememberBlob(0, 1, "a", 10, []byte("aaa"))
	k.rememberBlob(0, 1, "b", 11, []byte("bbb"))
	// Touch "a" so "b" becomes least recently used.
	if _, ok := k.blob(10, 0, 3); !ok {
		t.Fatal("missing blob a")
	}
	k.rememberBlob(0, 1, "c", 12, []byte("ccc"))
	if _, ok := k.blob(11, 0, 3); ok {
		t.Fatal("expected LRU blob b to be evicted")
	}
	if _, ok := k.blob(10, 0, 3); !ok {
		t.Fatal("expected promoted blob a to stay")
	}
	if _, ok := k.who[1]["b"]; ok {
		t.Fatal("evicted blob b leaked in k.who")
	}
}

func TestDirLRUEvictionAndEntryBudget(t *testing.T) {
	k := newKernel()
	k.dirCap = 2
	k.dirEntryCap = 4
	k.rememberDir(0, 10, []wire.Dirent{{Name: "a"}, {Name: "b"}})
	k.rememberDir(0, 11, []wire.Dirent{{Name: "c"}, {Name: "d"}})
	// Touch dir 10 so dir 11 is LRU.
	if _, ok := k.dir(10); !ok {
		t.Fatal("missing dir 10")
	}
	k.rememberDir(0, 12, []wire.Dirent{{Name: "e"}})
	if _, ok := k.dir(11); ok {
		t.Fatal("expected LRU dir 11 to be evicted")
	}
	if _, ok := k.dir(10); !ok {
		t.Fatal("expected promoted dir 10 to stay")
	}
	// Entry budget: dir 10 was promoted above dir 12, so adding 3 entries evicts
	// dir 12 (1) then dir 10 (2) to stay within dirEntryCap=4.
	k.rememberDir(0, 13, []wire.Dirent{{Name: "x"}, {Name: "y"}, {Name: "z"}})
	if _, ok := k.dir(10); ok {
		t.Fatal("expected dir 10 evicted by entry budget")
	}
	if k.dirEntries != 3 {
		t.Fatalf("dirEntries = %d, want 3", k.dirEntries)
	}
}

type stubPageCaller struct {
	pages    map[string]wire.Result
	errs     map[string]error
	released []string
}

func (s *stubPageCaller) Releases() <-chan struct{} { return nil }

func (s *stubPageCaller) Call(_ context.Context, method string, p wire.Params) (wire.Result, error) {
	if method == wire.Releasedir {
		s.released = append(s.released, p.Cursor)
		return wire.Result{}, nil
	}
	if err := s.errs[p.Cursor]; err != nil {
		return wire.Result{}, err
	}
	return s.pages[p.Cursor], nil
}

func TestDirHandlePaginationAndEarlyRelease(t *testing.T) {
	c := &stubPageCaller{pages: map[string]wire.Result{
		"":   {Entries: []wire.Dirent{{Name: "a", Attr: wire.Attr{Ino: 2}}, {Name: "b", Attr: wire.Attr{Ino: 3}}}, Next: "p2"},
		"p2": {Entries: []wire.Dirent{{Name: "c", Attr: wire.Attr{Ino: 4}}}, Next: ""},
	}}
	d := &dirHandle{c: c, ino: 1}
	ctx := context.Background()
	var got []string
	for {
		de, errno := d.Readdirent(ctx)
		if errno != 0 {
			t.Fatalf("Readdirent: %v", errno)
		}
		if de == nil {
			break
		}
		got = append(got, de.Name)
	}
	if len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("entries = %v, want [a b c]", got)
	}
	// Seekdir(0) after paging reloads page 1, and early Releasedir closes cursor p2.
	if errno := d.Seekdir(ctx, 0); errno != 0 {
		t.Fatalf("Seekdir: %v", errno)
	}
	de, errno := d.Readdirent(ctx)
	if errno != 0 || de == nil || de.Name != "a" {
		t.Fatalf("after seek: %+v %v", de, errno)
	}
	d.Releasedir(ctx, 0)
	if len(c.released) != 1 || c.released[0] != "p2" {
		t.Fatalf("released cursors = %v, want [p2]", c.released)
	}
}

func TestDirHandleContinuationEpochAndError(t *testing.T) {
	k := newKernel()
	parent := &node{k: k, ino: 1}
	c := &stubPageCaller{
		pages: map[string]wire.Result{
			"":   {Entries: []wire.Dirent{{Name: "a", Attr: wire.Attr{Ino: 2}}}, Next: "p2"},
			"p2": {Entries: []wire.Dirent{{Name: "b", Attr: wire.Attr{Ino: 3}}}, Next: "p3"},
		},
		errs: map[string]error{"p3": &wire.Error{Code: wire.ErrnoToWire(syscall.ESTALE), Message: "stale"}},
	}
	d := &dirHandle{parent: parent, c: c, ino: 1}
	ctx := context.Background()
	if _, errno := d.Readdirent(ctx); errno != 0 {
		t.Fatalf("page 1: %v", errno)
	}
	gen1 := d.gen
	// Resync between pages: continuation must keep initial gen1.
	k.drop(wire.Change{})
	if _, errno := d.Readdirent(ctx); errno != 0 {
		t.Fatalf("page 2: %v", errno)
	}
	if d.gen != gen1 {
		t.Fatalf("d.gen = %d after resync, want initial %d", d.gen, gen1)
	}
	// Continuation error must persist across retries until Seekdir(0) and keep cursor releasable.
	if _, errno := d.Readdirent(ctx); errno != syscall.ESTALE {
		t.Fatalf("page 3 err = %v, want ESTALE", errno)
	}
	if _, errno := d.Readdirent(ctx); errno != syscall.ESTALE {
		t.Fatalf("retry after err = %v, want ESTALE (not EOF)", errno)
	}
	d.Releasedir(ctx, 0)
	if len(c.released) != 1 || c.released[0] != "p3" {
		t.Fatalf("released = %v, want [p3]", c.released)
	}
}

func TestRememberBlobPreservesNameAcrossReplace(t *testing.T) {
	k := newKernel()
	gen := k.epoch()
	k.rememberBlob(gen, 1, "b", 7, []byte("new-b"))
	// Delayed prefetch of old name "a" for the same inode 7 must not erase "b".
	k.rememberBlob(gen, 1, "a", 7, []byte("old-a"))
	k.forgetName(1, "b")
	if _, ok := k.blob(7, 0, 8); ok {
		t.Fatal("blob 7 survived forgetName(1, b) after replacement under old name a")
	}
	k.mu.Lock()
	left := len(k.who)
	k.mu.Unlock()
	if left != 0 {
		t.Fatalf("who map not cleaned up after eviction: %d entries left", left)
	}
}

func TestDropCoalescedClearsOwnMarks(t *testing.T) {
	k := newKernel()
	k.own(1, "f")
	k.own(1, "f")
	k.drop(wire.Change{Parent: 1, Name: "f", Coalesced: true})
	if k.take(1, "f") {
		t.Fatal("residual ownN mark remained after coalesced drop")
	}
}
