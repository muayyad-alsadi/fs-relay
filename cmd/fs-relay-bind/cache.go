package main

import (
	"container/list"
	"context"
	"sync"
	"sync/atomic"

	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fs"
)

const maxHeld = 64 << 20

// maxDirs and maxDirEntries cap directory listings kept from readdirs.
const (
	maxDirs       = 8192
	maxDirEntries = 100000
)

type ownKey struct {
	parent uint64
	name   string
}

type blobEntry struct {
	ino   uint64
	names []ownKey
	data  []byte
}

type dirCacheEntry struct {
	ino     uint64
	entries []wire.Dirent
}

// kernel remembers protocol inodes so an eviction can drop the kernel cache.
// The loop is the only caller of NotifyEntry and NotifyContent.
// body holds small files prefetched from a listing, evicted in LRU order.
// dirs holds child directory listings, evicted in LRU order. ownN counts
// names this mount just changed, so the matching eviction does not drop it.
type kernel struct {
	mu          sync.Mutex
	byID        map[uint64]*fs.Inode
	body        map[uint64]*list.Element
	bodyLRU     *list.List
	who         map[uint64]map[string]uint64
	dirs        map[uint64]*list.Element
	dirLRU      *list.List
	ownN        map[ownKey]int
	held        int
	dirEntries  int
	bodyCap     int
	dirCap      int
	dirEntryCap int
	// gen counts resyncs. A fetch or an attribute from before a resync
	// carries an older gen, and the cache refuses it.
	gen atomic.Uint64
}

// epoch returns the resync count. A fetch reads it before it calls the
// server and passes it back with the result.
func (k *kernel) epoch() (gen uint64) {
	if k != nil {
		gen = k.gen.Load()
	}
	return gen
}

func newKernel() *kernel {
	return &kernel{byID: map[uint64]*fs.Inode{}}
}

func (k *kernel) track(id uint64, ino *fs.Inode) {
	k.mu.Lock()
	k.byID[id] = ino
	k.mu.Unlock()
}

func (k *kernel) untrack(id uint64) {
	k.mu.Lock()
	delete(k.byID, id)
	k.mu.Unlock()
}

func (k *kernel) loop(ctx context.Context, events <-chan wire.Change) {
	for {
		select {
		case <-ctx.Done():
			return
		case ch, ok := <-events:
			if !ok {
				return
			}
			k.drop(ch)
		}
	}
}

func (k *kernel) bodyLimit() int {
	if k.bodyCap > 0 {
		return k.bodyCap
	}
	return maxHeld
}

func (k *kernel) dirLimits() (int, int) {
	dc, ec := k.dirCap, k.dirEntryCap
	if dc <= 0 {
		dc = maxDirs
	}
	if ec <= 0 {
		ec = maxDirEntries
	}
	return dc, ec
}

// rememberBlob keeps a prefetched body, evicting LRU blobs when full.
// gen is k.epoch() from before the fetch: a body fetched before a resync is refused.
func (k *kernel) rememberBlob(gen, parent uint64, name string, ino uint64, data []byte) {
	if ino == 0 || len(data) == 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if gen != k.gen.Load() {
		return
	}
	limit := k.bodyLimit()
	if len(data) > limit {
		return
	}
	k.ensure()
	var prevNames []ownKey
	if elem, ok := k.body[ino]; ok {
		ent := elem.Value.(*blobEntry)
		prevNames = ent.names
		k.held -= len(ent.data)
		k.bodyLRU.Remove(elem)
		delete(k.body, ino)
	}
	for k.held+len(data) > limit && k.bodyLRU.Len() > 0 {
		oldest := k.bodyLRU.Back().Value.(*blobEntry)
		k.dropBody(oldest.ino)
	}
	if k.held+len(data) > limit {
		for _, nk := range prevNames {
			if names := k.who[nk.parent]; names != nil && names[nk.name] == ino {
				delete(names, nk.name)
			}
		}
		return
	}
	ent := &blobEntry{
		ino:   ino,
		names: appendOwnKey(prevNames, ownKey{parent, name}),
		data:  append([]byte(nil), data...),
	}
	k.body[ino] = k.bodyLRU.PushFront(ent)
	k.held += len(ent.data)
	if k.who[parent] == nil {
		k.who[parent] = map[string]uint64{}
	}
	k.who[parent][name] = ino
}

func (k *kernel) blob(ino uint64, off int64, n int) ([]byte, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	elem, ok := k.body[ino]
	if !ok {
		return nil, false
	}
	src := elem.Value.(*blobEntry).data
	if off < 0 || off > int64(len(src)) {
		return nil, false
	}
	k.bodyLRU.MoveToFront(elem)
	end := off + int64(n)
	if end > int64(len(src)) {
		end = int64(len(src))
	}
	out := make([]byte, end-off)
	copy(out, src[off:end])
	return out, true
}

func (k *kernel) forgetName(parent uint64, name string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	ino := k.who[parent][name]
	if ino == 0 {
		return
	}
	k.dropBody(ino)
}

// forgetIno drops any prefetched small-file bytes cached for ino.
func (k *kernel) forgetIno(ino uint64) {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dropBody(ino)
}

func (k *kernel) ensure() {
	if k.body == nil {
		k.body = map[uint64]*list.Element{}
		k.bodyLRU = list.New()
		k.who = map[uint64]map[string]uint64{}
	}
}

func appendOwnKey(keys []ownKey, key ownKey) []ownKey {
	for _, existing := range keys {
		if existing == key {
			return keys
		}
	}
	return append(keys, key)
}

func (k *kernel) dropBody(ino uint64) {
	elem, ok := k.body[ino]
	if !ok {
		return
	}
	ent := elem.Value.(*blobEntry)
	k.held -= len(ent.data)
	k.bodyLRU.Remove(elem)
	delete(k.body, ino)
	for _, nk := range ent.names {
		if names := k.who[nk.parent]; names != nil && names[nk.name] == ino {
			delete(names, nk.name)
			if len(names) == 0 {
				delete(k.who, nk.parent)
			}
		}
	}
}

func (k *kernel) own(parent uint64, name string) {
	if k == nil || parent == 0 || name == "" {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.ownN == nil {
		k.ownN = map[ownKey]int{}
	}
	k.ownN[ownKey{parent, name}]++
}

func (k *kernel) disown(parent uint64, name string) {
	if k == nil || parent == 0 || name == "" {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.dropOwn(ownKey{parent, name})
}

func (k *kernel) take(parent uint64, name string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	key := ownKey{parent, name}
	if k.ownN[key] == 0 {
		return false
	}
	k.dropOwn(key)
	return true
}

func (k *kernel) dropOwn(key ownKey) {
	n := k.ownN[key]
	if n <= 1 {
		delete(k.ownN, key)
		return
	}
	k.ownN[key] = n - 1
}

// rememberDir keeps a prefetched listing, evicting LRU dirs when full.
// gen is as for rememberBlob.
func (k *kernel) rememberDir(gen, ino uint64, entries []wire.Dirent) {
	if k == nil || ino == 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if gen != k.gen.Load() {
		return
	}
	dirCap, entryCap := k.dirLimits()
	if len(entries) > entryCap {
		return
	}
	if k.dirs == nil {
		k.dirs = map[uint64]*list.Element{}
		k.dirLRU = list.New()
	}
	k.dropDir(ino)
	for (len(k.dirs) >= dirCap || k.dirEntries+len(entries) > entryCap) && k.dirLRU.Len() > 0 {
		oldest := k.dirLRU.Back().Value.(*dirCacheEntry)
		k.dropDir(oldest.ino)
	}
	if entries == nil {
		entries = []wire.Dirent{}
	}
	ent := &dirCacheEntry{ino: ino, entries: entries}
	k.dirs[ino] = k.dirLRU.PushFront(ent)
	k.dirEntries += len(entries)
}

func (k *kernel) dropDir(ino uint64) {
	elem, ok := k.dirs[ino]
	if !ok {
		return
	}
	ent := elem.Value.(*dirCacheEntry)
	k.dirEntries -= len(ent.entries)
	k.dirLRU.Remove(elem)
	delete(k.dirs, ino)
}

func (k *kernel) dir(ino uint64) ([]wire.Dirent, bool) {
	if k == nil {
		return nil, false
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	elem, ok := k.dirs[ino]
	if !ok {
		return nil, false
	}
	k.dirLRU.MoveToFront(elem)
	return elem.Value.(*dirCacheEntry).entries, true
}

// resync drops the prefetched bodies and listings, and the attributes the
// nodes remember. Only a change drops them, and changes may be lost while
// the event stream is down (docs/limits.md, L7). The new gen makes the
// cache refuse a fetch that started before the resync, and makes each node
// ask the server for its attributes again. Kernel entries expire on their
// own timeouts.
func (k *kernel) resync() {
	k.mu.Lock()
	inodes := make([]*fs.Inode, 0, len(k.byID))
	for _, in := range k.byID {
		inodes = append(inodes, in)
	}
	k.gen.Add(1)
	k.body, k.bodyLRU, k.who = nil, nil, nil
	k.dirs, k.dirLRU = nil, nil
	k.ownN = nil
	k.held, k.dirEntries = 0, 0
	k.mu.Unlock()
	for _, in := range inodes {
		in.NotifyContent(0, 0)
	}
}

func (k *kernel) drop(ch wire.Change) {
	if ch.IsResync() {
		k.resync()
		return
	}
	k.forgetName(ch.Parent, ch.Name)
	var ours bool
	if !ch.Coalesced {
		ours = k.take(ch.Parent, ch.Name)
	}
	k.mu.Lock()
	if ch.Coalesced {
		delete(k.ownN, ownKey{ch.Parent, ch.Name})
	}
	k.dropDir(ch.Parent)
	parent := k.byID[ch.Parent]
	k.mu.Unlock()
	if parent == nil {
		return
	}
	if !ours {
		parent.NotifyEntry(ch.Name)
	}
	child := parent.GetChild(ch.Name)
	if child == nil {
		return
	}
	child.NotifyContent(0, 0)
	n, ok := child.Operations().(*node)
	if !ok {
		return
	}
	k.mu.Lock()
	k.dropDir(n.ino)
	k.mu.Unlock()
	if !ours {
		n.forgetAttr()
	}
}
