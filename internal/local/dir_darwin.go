package local

import (
	"syscall"

	"fs-relay/internal/wire"

	"golang.org/x/sys/unix"
)

// renameAt renames oldAbs to newAbs and wraps a failure. The wire
// no-replace flag becomes renamex_np(RENAME_EXCL).
func renameAt(oldAbs, newAbs string, flags uint32) error {
	var x uint32
	if flags&wire.RenameNoReplace != 0 {
		x = unix.RENAME_EXCL
	}
	if err := unix.RenameatxNp(unix.AT_FDCWD, oldAbs, unix.AT_FDCWD, newAbs, x); err != nil {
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
		Atim:  unix.Timespec{Sec: st.Atimespec.Sec, Nsec: st.Atimespec.Nsec},
		Mtim:  unix.Timespec{Sec: st.Mtimespec.Sec, Nsec: st.Mtimespec.Nsec},
		Ctim:  unix.Timespec{Sec: st.Ctimespec.Sec, Nsec: st.Ctimespec.Nsec},
	}
}
