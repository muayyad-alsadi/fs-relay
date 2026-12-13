package wire

import "syscall"

// ErrnoToWire returns the wire code of a host errno. The wire carries the
// Linux numbers, so on Linux the number passes unchanged.
func ErrnoToWire(e syscall.Errno) uint32 {
	return uint32(e)
}

// ErrnoFromWire returns the host errno of a wire code. On Linux the code
// is already native.
func ErrnoFromWire(code uint32) syscall.Errno {
	return syscall.Errno(code)
}
