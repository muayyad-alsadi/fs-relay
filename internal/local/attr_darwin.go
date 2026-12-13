package local

import (
	"runtime"
	"sync"
	"time"
	"unsafe"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

// utimeNow and utimeOmit are the special nanosecond values of utimensat,
// from sys/stat.h. x/sys does not define them for macOS.
const (
	utimeNow  = -1
	utimeOmit = -2
)

// nameMax is the longest name on APFS and HFS+. macOS statfs does not
// report it.
const nameMax = 255

// fsNames returns the longest name and the fragment size of a filesystem.
// macOS has no fragment size, so it is the block size.
func fsNames(st *unix.Statfs_t) (nameLen, frsize uint32) {
	return nameMax, st.Bsize
}

// pathBufs holds the buffers of fdPath. A pooled buffer is on the heap,
// and the Go heap does not move, so its address stays valid while the
// kernel writes to it. A buffer local to fdPath can stay on the stack,
// which moves when it grows.
var pathBufs = sync.Pool{New: func() any { return new([unix.PathMax]byte) }}

// fdPath returns the path of the open file fd, from fcntl(F_GETPATH).
// macOS has no /proc. x/sys has no F_GETPATH call, so the buffer address
// goes through FcntlInt.
func fdPath(fd int) (string, error) {
	buf := pathBufs.Get().(*[unix.PathMax]byte)
	defer pathBufs.Put(buf)
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETPATH, int(uintptr(unsafe.Pointer(&buf[0]))))
	runtime.KeepAlive(buf)
	if err != nil {
		return "", err
	}
	return unix.ByteSliceToString(buf[:]), nil
}

// applyTimesFH updates atime and mtime on the open descriptor fd.
// macOS x/sys has no futimens, so this uses futimes (microsecond
// precision) to stay bound to fd even if its pathname changes.
func applyTimesFH(fd int, p wire.Params) error {
	at, mt, ok := timePair(p)
	if !ok {
		return nil
	}
	if at.Nsec == utimeNow && mt.Nsec == utimeNow {
		return unix.Futimes(fd, nil)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	tv := []unix.Timeval{
		resolveTimeval(at, st.Atim, now),
		resolveTimeval(mt, st.Mtim, now),
	}
	return unix.Futimes(fd, tv)
}

func resolveTimeval(req, cur unix.Timespec, now int64) unix.Timeval {
	switch req.Nsec {
	case utimeNow:
		return unix.NsecToTimeval(now)
	case utimeOmit:
		return unix.NsecToTimeval(cur.Nano())
	default:
		return unix.NsecToTimeval(req.Nano())
	}
}
