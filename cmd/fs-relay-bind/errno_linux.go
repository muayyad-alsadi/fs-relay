package main

import "syscall"

// fromWireErrno returns the errno for a wire code. The wire uses Linux
// numbers, so on Linux the code is already native.
func fromWireErrno(code uint32) syscall.Errno {
	return syscall.Errno(code)
}
