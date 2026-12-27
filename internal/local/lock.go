package local

import (
	"context"
	"syscall"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

// The three byte ranges SQLite locks. They are the hot path.
const (
	pendingByte  uint64 = 0x40000000
	reservedByte uint64 = 0x40000001
	sharedStart  uint64 = 0x40000002
	sharedEnd    uint64 = sharedStart + 510 - 1
	endOfFile    uint64 = ^uint64(0)
)

// lockKey names one holder. The kernel owner alone is not unique across mounts.
type lockKey struct {
	client string
	owner  uint64
}

type lockWaiter struct {
	key   lockKey
	fh    uint64
	start uint64
	end   uint64
	typ   uint32
	flock bool
}

// lockSpan is one byte range held by one owner. end is inclusive.
type lockSpan struct {
	start uint64
	end   uint64
	typ   uint32
	pid   uint32
}

type lockOwner struct {
	key   lockKey
	fh    [2]uint64
	nfh   uint8
	more  []uint64
	flock uint32
	spans []lockSpan
}

func (o *lockOwner) addFH(fh uint64) {
	if fh == 0 || o.hasFH(fh) {
		return
	}
	if o.nfh < uint8(len(o.fh)) {
		o.fh[o.nfh] = fh
		o.nfh++
		return
	}
	o.more = append(o.more, fh)
}

func (o *lockOwner) hasFH(fh uint64) bool {
	for i := uint8(0); i < o.nfh; i++ {
		if o.fh[i] == fh {
			return true
		}
	}
	for _, x := range o.more {
		if x == fh {
			return true
		}
	}
	return false
}

// lockRec is one inode's lock state. It is allocated on the first lock and
// lives as long as the inode.
type lockRec struct {
	pendingR  uint32
	overflow  uint32 // non-canonical spans, any type
	reserved  lockKey
	pending   lockKey
	exclusive lockKey
	owners    []lockOwner
	waiters   []lockWaiter
	pool      [][]lockSpan
	wake      bool
}

func canonical(start, end uint64, typ uint32) bool {
	switch {
	case start == pendingByte && end == pendingByte:
		return typ == wire.LockRead || typ == wire.LockWrite
	case start == reservedByte && end == reservedByte:
		return typ == wire.LockWrite
	case start == sharedStart && end == sharedEnd:
		return typ == wire.LockRead || typ == wire.LockWrite
	}
	return false
}

func overlap(aStart, aEnd, bStart, bEnd uint64) bool {
	return aStart <= bEnd && bStart <= aEnd
}

func (r *lockRec) find(key lockKey) *lockOwner {
	for i := range r.owners {
		if r.owners[i].key == key {
			return &r.owners[i]
		}
	}
	return nil
}

func (r *lockRec) owner(key lockKey, fh uint64) *lockOwner {
	if o := r.find(key); o != nil {
		o.addFH(fh)
		return o
	}
	var spans []lockSpan
	if n := len(r.pool); n > 0 {
		spans = r.pool[n-1][:0]
		r.pool = r.pool[:n-1]
	}
	o := lockOwner{key: key, spans: spans}
	o.addFH(fh)
	r.owners = append(r.owners, o)
	return &r.owners[len(r.owners)-1]
}

func (r *lockRec) remove(key lockKey) {
	for i := range r.owners {
		if r.owners[i].key != key {
			continue
		}
		last := len(r.owners) - 1
		r.pool = append(r.pool, r.owners[i].spans[:0])
		r.owners[i] = r.owners[last]
		r.owners[last] = lockOwner{}
		r.owners = r.owners[:last]
		return
	}
}

const maxWaiters = 64

// addWaiter records a waiting setlkw request if not already present,
// capping per-inode waiter state at maxWaiters.
func (r *lockRec) addWaiter(w lockWaiter) {
	if w.key.client == "" {
		return
	}
	for i := range r.waiters {
		cur := r.waiters[i]
		if cur.key == w.key && cur.fh == w.fh && cur.typ == w.typ && cur.flock == w.flock &&
			(cur == w || cur.start >= w.start && cur.end <= w.end) {
			r.waiters[i] = w
			return
		}
	}
	if len(r.waiters) >= maxWaiters {
		r.waiters[0] = w
		return
	}
	r.waiters = append(r.waiters, w)
}

// keepWaiters retains only waiters for which keep returns true.
func (r *lockRec) keepWaiters(keep func(lockWaiter) bool) {
	out := r.waiters[:0]
	for _, w := range r.waiters {
		if keep(w) {
			out = append(out, w)
		}
	}
	clear(r.waiters[len(out):])
	r.waiters = out
}

// waiterDone reports whether key applying typ on [start, end] satisfies or cancels w.
func (r *lockRec) waiterDone(w lockWaiter, key lockKey, start, end uint64, typ uint32) bool {
	if w.key != key || w.flock || start > w.start || end < w.end {
		return false
	}
	if typ == wire.LockUnlock {
		return !r.wake || !r.conflicts(w.key, w.start, w.end, w.typ)
	}
	return w.typ == wire.LockRead || typ == wire.LockWrite
}

func (o *lockOwner) empty() bool {
	return len(o.spans) == 0 && o.flock == 0
}

// trim removes [start, end] from this owner, keeping any bytes on either side.
// It reports whether any trimmed span was a write lock.
func (o *lockOwner) trim(start, end uint64) bool {
	wrote := false
	out := o.spans[:0]
	for _, s := range o.spans {
		if s.end < start || s.start > end {
			out = append(out, s)
			continue
		}
		if s.typ == wire.LockWrite {
			wrote = true
		}
		if s.start < start {
			out = append(out, lockSpan{start: s.start, end: start - 1, typ: s.typ, pid: s.pid})
		}
		if s.end > end {
			out = append(out, lockSpan{start: end + 1, end: s.end, typ: s.typ, pid: s.pid})
		}
	}
	o.spans = out
	return wrote
}

// exact returns the type of a span covering exactly [start, end].
func (o *lockOwner) exact(start, end uint64) (uint32, bool) {
	for _, s := range o.spans {
		if s.start == start && s.end == end {
			return s.typ, true
		}
	}
	return 0, false
}

func (o *lockOwner) canonicalOnly() bool {
	for _, s := range o.spans {
		if !canonical(s.start, s.end, s.typ) {
			return false
		}
	}
	return true
}

func heldByOther(holder, self lockKey) bool {
	return holder != (lockKey{}) && holder != self
}

// sqliteFastConflict resolves canonical SQLite byte-range conflicts when no
// non-canonical spans exist. handled is false when a full owner scan is needed.
func (r *lockRec) sqliteFastConflict(self lockKey, start, end uint64, typ uint32) (blocked, handled bool) {
	if start == pendingByte && end == pendingByte {
		if heldByOther(r.pending, self) {
			return true, true
		}
		if typ == wire.LockRead || r.pendingR == 0 {
			return false, true
		}
		return false, false
	}
	if typ == wire.LockRead && start == sharedStart && end == sharedEnd {
		return heldByOther(r.exclusive, self), true
	}
	if typ == wire.LockWrite && start == reservedByte && end == reservedByte {
		return heldByOther(r.reserved, self), true
	}
	return false, false
}

// conflicts reports whether another owner blocks this request.
func (r *lockRec) conflicts(self lockKey, start, end uint64, typ uint32) bool {
	if r.overflow == 0 {
		if blocked, handled := r.sqliteFastConflict(self, start, end, typ); handled {
			return blocked
		}
	}
	_, found := r.blocker(self, start, end, typ)
	return found
}

// replaceSpan removes any existing overlap on [start, end] and appends the new span.
func (o *lockOwner) replaceSpan(start, end uint64, typ uint32, pid uint32) {
	o.trim(start, end)
	o.spans = append(o.spans, lockSpan{start: start, end: end, typ: typ, pid: pid})
}

// put takes [start, end] for one owner, replacing that owner's own overlap.
func (r *lockRec) put(key lockKey, fh uint64, start, end uint64, typ uint32, pid uint32) {
	o := r.owner(key, fh)
	if canonical(start, end, typ) && o.canonicalOnly() {
		r.apply(o, start, end, typ, pid)
		return
	}
	if o.trim(start, end) && typ == wire.LockRead {
		r.wake = true
	}
	o.spans = append(o.spans, lockSpan{start: start, end: end, typ: typ, pid: pid})
	r.recount()
}

// apply updates canonical SQLite lock counters in place without a full recount.
func (r *lockRec) apply(o *lockOwner, start, end uint64, typ uint32, pid uint32) {
	switch start {
	case pendingByte:
		r.applyPending(o, typ, pid)
	case reservedByte:
		o.replaceSpan(start, end, typ, pid)
		r.reserved = o.key
	case sharedStart:
		r.applyShared(o, typ, pid)
	}
}

func (r *lockRec) applyPending(o *lockOwner, typ uint32, pid uint32) {
	if typ == wire.LockWrite {
		o.replaceSpan(pendingByte, pendingByte, typ, pid)
		r.pending = o.key
		return
	}
	cur, ok := o.exact(pendingByte, pendingByte)
	if ok && cur == wire.LockRead {
		return
	}
	if ok && cur == wire.LockWrite {
		o.trim(pendingByte, pendingByte)
		if r.pending == o.key {
			r.pending = lockKey{}
		}
		r.wake = true
	}
	o.spans = append(o.spans, lockSpan{start: pendingByte, end: pendingByte, typ: typ, pid: pid})
	r.pendingR++
}

func (r *lockRec) applyShared(o *lockOwner, typ uint32, pid uint32) {
	if typ == wire.LockWrite {
		o.replaceSpan(sharedStart, sharedEnd, typ, pid)
		r.exclusive = o.key
		return
	}
	if r.exclusive == o.key {
		o.trim(sharedStart, sharedEnd)
		r.exclusive = lockKey{}
		r.wake = true
	}
	if _, ok := o.exact(sharedStart, sharedEnd); !ok {
		o.spans = append(o.spans, lockSpan{start: sharedStart, end: sharedEnd, typ: typ, pid: pid})
	}
}

// overlaps reports whether this owner holds any span overlapping [start, end].
func (o *lockOwner) overlaps(start, end uint64) bool {
	for _, s := range o.spans {
		if overlap(s.start, s.end, start, end) {
			return true
		}
	}
	return false
}

// unlock drops the range for one owner. It is a no-op for a range not held.
func (r *lockRec) unlock(key lockKey, start, end uint64) {
	o := r.find(key)
	if o == nil || !o.overlaps(start, end) {
		return
	}
	o.trim(start, end)
	if o.empty() {
		r.remove(key)
	}
	r.recount()
	r.wake = true
}

func (o *lockOwner) blockingSpan(start, end uint64, typ uint32) (lockSpan, bool) {
	for _, s := range o.spans {
		if !overlap(s.start, s.end, start, end) {
			continue
		}
		if s.typ == wire.LockWrite || typ == wire.LockWrite {
			return s, true
		}
	}
	return lockSpan{}, false
}

func (r *lockRec) blocker(self lockKey, start, end uint64, typ uint32) (lockSpan, bool) {
	for i := range r.owners {
		if r.owners[i].key == self {
			continue
		}
		if s, found := r.owners[i].blockingSpan(start, end, typ); found {
			return s, true
		}
	}
	return lockSpan{}, false
}

// recount rebuilds the canonical counters from the owners. It runs on a
// partial range change, not on the hot path.
func (r *lockRec) recount() {
	r.pendingR, r.overflow = 0, 0
	r.reserved, r.pending, r.exclusive = lockKey{}, lockKey{}, lockKey{}
	for i := range r.owners {
		key := r.owners[i].key
		for _, s := range r.owners[i].spans {
			r.recountSpan(key, s)
		}
	}
}

func (r *lockRec) recountSpan(key lockKey, s lockSpan) {
	switch {
	case s.start == pendingByte && s.end == pendingByte && s.typ == wire.LockRead:
		r.pendingR++
	case s.start == pendingByte && s.end == pendingByte && s.typ == wire.LockWrite:
		r.pending = key
	case s.start == reservedByte && s.end == reservedByte && s.typ == wire.LockWrite:
		r.reserved = key
	case s.start == sharedStart && s.end == sharedEnd && s.typ == wire.LockRead:
		// Canonical read span; no fast-path counter needed.
	case s.start == sharedStart && s.end == sharedEnd && s.typ == wire.LockWrite:
		r.exclusive = key
	default:
		r.overflow++
	}
}

const (
	flockNone      uint32 = 0
	flockShared    uint32 = 1
	flockExclusive uint32 = 2
)

// flockConflicts reports whether another owner holds a flock conflicting with typ.
func (r *lockRec) flockConflicts(self lockKey, typ uint32) bool {
	for i := range r.owners {
		o := &r.owners[i]
		if o.key == self || o.flock == flockNone {
			continue
		}
		if typ == wire.LockWrite || o.flock == flockExclusive {
			return true
		}
	}
	return false
}

func (r *lockRec) flockUnlock(key lockKey) {
	o := r.find(key)
	if o == nil {
		return
	}
	if o.flock != flockNone {
		o.flock = flockNone
		r.wake = true
	}
	if o.empty() {
		r.remove(key)
	}
}

// flockSet acquires, downgrades, or releases a whole-file flock lock for key.
func (r *lockRec) flockSet(key lockKey, fh uint64, typ uint32) error {
	switch typ {
	case wire.LockUnlock:
		r.flockUnlock(key)
		return nil
	case wire.LockRead, wire.LockWrite:
		if r.flockConflicts(key, typ) {
			return syscall.EAGAIN
		}
		want := flockShared
		if typ == wire.LockWrite {
			want = flockExclusive
		}
		o := r.owner(key, fh)
		if want == flockShared && o.flock == flockExclusive {
			r.wake = true
		}
		o.flock = want
		return nil
	default:
		return syscall.EINVAL
	}
}

// dropFH drops every owner that last named this file handle.
func (r *lockRec) dropFH(fh uint64) bool {
	if fh != 0 {
		r.keepWaiters(func(w lockWaiter) bool { return w.fh != fh })
	}
	changed := false
	for i := len(r.owners) - 1; i >= 0; i-- {
		if !r.owners[i].hasFH(fh) {
			continue
		}
		r.remove(r.owners[i].key)
		changed = true
	}
	if changed {
		r.recount()
		r.wake = true
	}
	return changed
}

// dropClient drops every lock one mount holds on this inode.
func (r *lockRec) dropClient(client string) bool {
	r.keepWaiters(func(w lockWaiter) bool { return w.key.client != client })
	changed := false
	for i := len(r.owners) - 1; i >= 0; i-- {
		if r.owners[i].key.client != client {
			continue
		}
		r.remove(r.owners[i].key)
		changed = true
	}
	if changed {
		r.recount()
		r.wake = true
	}
	return changed
}

// entry returns an inode's entry. The caller holds t.mu.
func (t *Tree) entry(ns string, ino uint64) (*entry, bool) {
	st := t.ns[ns]
	if st == nil {
		return nil, false
	}
	e, ok := st.byIno[ino]
	return e, ok
}

// record returns an inode's lock record, allocating on first use.
// The caller holds t.mu.
func (t *Tree) record(e *entry) *lockRec {
	if e.locks == nil {
		e.locks = &lockRec{}
	}
	return e.locks
}

// lockTarget resolves p to a regular-file inode and composite lock owner key.
func lockTarget(t *Tree, p wire.Params) (uint64, lockKey, error) {
	ino := p.Inode
	if ino == 0 && p.Fh != 0 {
		if id, ok := t.InodeOf(p.Fh); ok {
			ino = id
		}
	}
	if ino == 0 || p.Client == "" {
		return 0, lockKey{}, syscall.EINVAL
	}
	rel, err := t.relOf(p.Namespace, ino)
	if err != nil {
		return 0, lockKey{}, err
	}
	abs, err := t.abs(p.Namespace, rel)
	if err != nil {
		return 0, lockKey{}, err
	}
	var st unix.Stat_t
	if err := unix.Stat(abs, &st); err != nil {
		return 0, lockKey{}, err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		return 0, lockKey{}, syscall.EINVAL
	}
	return ino, lockKey{client: p.Client, owner: p.Owner}, nil
}

func lockRange(p wire.Params) (uint64, uint64, error) {
	if p.Offset < 0 {
		return 0, 0, syscall.EINVAL
	}
	start := uint64(p.Offset)
	if p.Size == 0 || p.Size == endOfFile {
		return start, endOfFile, nil
	}
	end := start + p.Size - 1
	if end < start {
		return 0, 0, syscall.EINVAL
	}
	return start, end, nil
}

func getlk(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	if err := ctx.Err(); err != nil {
		return wire.Result{}, err
	}
	ino, key, err := lockTarget(t, p)
	if err != nil {
		return wire.Result{}, wrap("getlk", err)
	}
	if p.Lock != wire.LockRead && p.Lock != wire.LockWrite {
		return wire.Result{}, wrap("getlk", syscall.EINVAL)
	}
	start, end, err := lockRange(p)
	if err != nil {
		return wire.Result{}, wrap("getlk", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entry(p.Namespace, ino)
	if !ok {
		return wire.Result{}, wrap("getlk", syscall.ENOENT)
	}
	rec := t.record(e)
	out := wire.Lock{Type: wire.LockUnlock}
	if s, found := rec.blocker(key, start, end, p.Lock); found {
		out = wire.Lock{Type: s.typ, Start: s.start, End: s.end, Pid: s.pid}
	}
	return wire.Result{Lock: &out}, nil
}

// prepLock validates a setlk or setlkw request and resolves its inode, owner key, and byte span.
func prepLock(ctx context.Context, t *Tree, p wire.Params) (uint64, lockKey, uint64, uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, lockKey{}, 0, 0, err
	}
	ino, key, err := lockTarget(t, p)
	if err != nil {
		return 0, lockKey{}, 0, 0, err
	}
	if p.Flags&^wire.FlagFlock != 0 {
		return 0, lockKey{}, 0, 0, syscall.EINVAL
	}
	start, end, err := lockRange(p)
	if err != nil {
		return 0, lockKey{}, 0, 0, err
	}
	return ino, key, start, end, nil
}

// runLock applies one setlk or setlkw change to an inode lock record under t.mu.
func runLock(rec *lockRec, key lockKey, start, end uint64, p wire.Params) error {
	if p.Flags&wire.FlagFlock != 0 {
		if err := rec.flockSet(key, p.Fh, p.Lock); err != nil {
			return err
		}
		rec.keepWaiters(func(w lockWaiter) bool { return w.key != key || !w.flock })
		return nil
	}
	switch p.Lock {
	case wire.LockUnlock:
		rec.unlock(key, start, end)
		rec.keepWaiters(func(w lockWaiter) bool {
			return !rec.waiterDone(w, key, start, end, p.Lock)
		})
	case wire.LockRead, wire.LockWrite:
		if rec.conflicts(key, start, end, p.Lock) {
			return syscall.EAGAIN
		}
		rec.put(key, p.Fh, start, end, p.Lock, p.Pid)
		rec.keepWaiters(func(w lockWaiter) bool {
			return !rec.waiterDone(w, key, start, end, p.Lock)
		})
	default:
		return syscall.EINVAL
	}
	return nil
}

// lockOp executes setlk or setlkw and invokes onWait under t.mu when the lock conflicts.
func lockOp(ctx context.Context, t *Tree, name string, p wire.Params, onWait func(*lockRec, lockWaiter)) (wire.Result, error) {
	ino, key, start, end, err := prepLock(ctx, t, p)
	if err != nil {
		return wire.Result{}, wrap(name, err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entry(p.Namespace, ino)
	if !ok {
		return wire.Result{}, wrap(name, syscall.ENOENT)
	}
	rec := t.record(e)
	if err := runLock(rec, key, start, end, p); err != nil {
		if err == syscall.EAGAIN && onWait != nil {
			onWait(rec, lockWaiter{
				key:   key,
				fh:    p.Fh,
				start: start,
				end:   end,
				typ:   p.Lock,
				flock: p.Flags&wire.FlagFlock != 0,
			})
		}
		return wire.Result{}, wrap(name, err)
	}
	return wire.Result{}, nil
}

// setlk acquires or releases a lock without registering a waiter on EAGAIN.
func setlk(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	return lockOp(ctx, t, "setlk", p, nil)
}

// setlkw acquires or releases a lock and records a waiter under t.mu on EAGAIN.
func setlkw(ctx context.Context, t *Tree, p wire.Params) (wire.Result, error) {
	return lockOp(ctx, t, "setlkw", p, func(rec *lockRec, w lockWaiter) {
		rec.addWaiter(w)
	})
}

// DropFH drops the locks an open held on one inode.
func (t *Tree) DropFH(ns string, ino, fh uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entry(ns, ino)
	if !ok || e.locks == nil {
		return false
	}
	return e.locks.dropFH(fh)
}

// DropOwner drops one owner's locks on one inode.
func (t *Tree) DropOwner(ns string, ino uint64, client string, owner uint64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entry(ns, ino)
	if !ok || e.locks == nil {
		return false
	}
	key := lockKey{client: client, owner: owner}
	e.locks.keepWaiters(func(w lockWaiter) bool { return w.key != key })
	if e.locks.find(key) == nil {
		return false
	}
	e.locks.remove(key)
	e.locks.recount()
	e.locks.wake = true
	return true
}

// ReleaseClient drops every lock one mount holds in a namespace.
func (t *Tree) ReleaseClient(ns, client string) bool {
	t.mu.Lock()
	recs := make([]*lockRec, 0, 8)
	if st := t.ns[ns]; st != nil {
		for _, e := range st.byIno {
			if e.locks != nil {
				recs = append(recs, e.locks)
			}
		}
	}
	changed := false
	for _, r := range recs {
		if r.dropClient(client) {
			changed = true
		}
	}
	t.mu.Unlock()
	t.dropClientCursors(ns, client)
	return changed
}

// InodeOf resolves a file handle to its protocol inode.
func (t *Tree) InodeOf(fh uint64) (uint64, bool) {
	return t.inoOf(fh)
}

// TookWake consumes a pending release wake and returns the inode when at least
// one client is waiting on it.
func (t *Tree) TookWake(ns string, p wire.Params) (uint64, bool) {
	ino := p.Inode
	if ino == 0 && p.Fh != 0 {
		ino, _ = t.inoOf(p.Fh)
	}
	if ino == 0 {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entry(ns, ino)
	if !ok || e.locks == nil || !e.locks.wake {
		return 0, false
	}
	e.locks.wake = false
	if len(e.locks.waiters) == 0 {
		return 0, false
	}
	return ino, true
}

// AnyWaiting reports whether any inode in ns has a waiting lock request.
func (t *Tree) AnyWaiting(ns string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.ns[ns]
	if st == nil {
		return false
	}
	for _, e := range st.byIno {
		if e.locks != nil && len(e.locks.waiters) > 0 {
			return true
		}
	}
	return false
}
