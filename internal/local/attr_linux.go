package local

import (
	"strconv"

	"fs-relay/internal/wire"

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

// applyTimesFH updates atime and mtime on the open descriptor fd.
func applyTimesFH(fd int, p wire.Params) error {
	return applyTimes("/proc/self/fd/"+strconv.Itoa(fd), p, 0)
}
