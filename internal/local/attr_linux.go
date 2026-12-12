package local

import (
	"strconv"

	"golang.org/x/sys/unix"
)

// utimeNow and utimeOmit are the special nanosecond values of utimensat.
const (
	utimeNow  = unix.UTIME_NOW
	utimeOmit = unix.UTIME_OMIT
)

// fsNames returns the longest name and the fragment size of a filesystem.
func fsNames(st *unix.Statfs_t) (nameLen, frsize uint32) {
	return uint32(st.Namelen), uint32(st.Frsize)
}

// fdPath returns a path that names the open file fd.
func fdPath(fd int) (string, error) {
	return "/proc/self/fd/" + strconv.Itoa(fd), nil
}
