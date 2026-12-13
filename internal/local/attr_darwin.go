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

// sysFsetattrlist is SYS_fsetattrlist on macOS (arm64 and amd64).
// x/sys exposes setattrlist(path) but not fsetattrlist(fd) or futimens.
const sysFsetattrlist = 229

// applyTimesFH updates atime and mtime on the open descriptor fd via
// fsetattrlist, so it stays bound to fd across renames, leaves omitted
// timestamps untouched in the kernel, and keeps nanosecond precision.
func applyTimesFH(fd int, p wire.Params) error {
	at, mt, ok := timePair(p)
	if !ok {
		return nil
	}
	if at.Nsec == utimeNow && mt.Nsec == utimeNow {
		return unix.Futimes(fd, nil)
	}
	al := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT}
	var ts [2]unix.Timespec
	n := 0
	now := unix.NsecToTimespec(time.Now().UnixNano())
	// ATTR_CMN_MODTIME (0x400) precedes ATTR_CMN_ACCTIME (0x1000).
	if mt.Nsec != utimeOmit {
		al.Commonattr |= unix.ATTR_CMN_MODTIME
		ts[n] = resolveTimespec(mt, now)
		n++
	}
	if at.Nsec != utimeOmit {
		al.Commonattr |= unix.ATTR_CMN_ACCTIME
		ts[n] = resolveTimespec(at, now)
		n++
	}
	_, _, errno := unix.Syscall6(
		sysFsetattrlist,
		uintptr(fd),
		uintptr(unsafe.Pointer(&al)),
		uintptr(unsafe.Pointer(&ts[0])),
		uintptr(n)*unsafe.Sizeof(ts[0]),
		0, 0,
	)
	if errno != 0 {
		return errno
	}
	return nil
}

func resolveTimespec(req, now unix.Timespec) unix.Timespec {
	if req.Nsec == utimeNow {
		return now
	}
	return req
}
