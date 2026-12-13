package local

import (
	"runtime"
	"unsafe"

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

// fdPath returns the path of the open file fd, from fcntl(F_GETPATH).
// macOS has no /proc. x/sys has no F_GETPATH call, so the buffer address
// goes through FcntlInt; the buffer is on the heap and kept alive.
func fdPath(fd int) (string, error) {
	buf := make([]byte, unix.PathMax)
	_, err := unix.FcntlInt(uintptr(fd), unix.F_GETPATH, int(uintptr(unsafe.Pointer(&buf[0]))))
	runtime.KeepAlive(buf)
	if err != nil {
		return "", err
	}
	return unix.ByteSliceToString(buf), nil
}
