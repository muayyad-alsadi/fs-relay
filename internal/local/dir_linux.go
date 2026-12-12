package local

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// renameAt renames oldAbs to newAbs and wraps a failure. flags are the
// wire rename flags, which are the Linux values.
func renameAt(oldAbs, newAbs string, flags uint32) error {
	if err := unix.Renameat2(unix.AT_FDCWD, oldAbs, unix.AT_FDCWD, newAbs, uint(flags)); err != nil {
		return wrap("rename", err)
	}
	return nil
}

func unixStat(st *syscall.Stat_t) unix.Stat_t {
	return unix.Stat_t{
		Mode:  st.Mode,
		Size:  st.Size,
		Nlink: st.Nlink,
		Uid:   st.Uid,
		Gid:   st.Gid,
		Atim:  unix.Timespec{Sec: st.Atim.Sec, Nsec: st.Atim.Nsec},
		Mtim:  unix.Timespec{Sec: st.Mtim.Sec, Nsec: st.Mtim.Nsec},
		Ctim:  unix.Timespec{Sec: st.Ctim.Sec, Nsec: st.Ctim.Nsec},
	}
}
