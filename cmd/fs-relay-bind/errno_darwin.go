package main

import "syscall"

// fromWireErrno returns the errno for a wire code. The wire carries the
// Linux numbers, which differ from macOS for many errors (EAGAIN is 11 on
// Linux and 35 here), so each is looked up in linuxErrno. A number the table
// does not know becomes EIO.
func fromWireErrno(code uint32) syscall.Errno {
	if e, ok := linuxErrno[code]; ok {
		return e
	}
	return syscall.EIO
}

// linuxErrno maps Linux errno numbers (literals, since the macOS build has no
// Linux constants) to the macOS constants of the same meaning.
var linuxErrno = map[uint32]syscall.Errno{
	1:   syscall.EPERM,
	2:   syscall.ENOENT,
	3:   syscall.ESRCH,
	4:   syscall.EINTR,
	5:   syscall.EIO,
	6:   syscall.ENXIO,
	7:   syscall.E2BIG,
	8:   syscall.ENOEXEC,
	9:   syscall.EBADF,
	10:  syscall.ECHILD,
	11:  syscall.EAGAIN,
	12:  syscall.ENOMEM,
	13:  syscall.EACCES,
	14:  syscall.EFAULT,
	15:  syscall.ENOTBLK,
	16:  syscall.EBUSY,
	17:  syscall.EEXIST,
	18:  syscall.EXDEV,
	19:  syscall.ENODEV,
	20:  syscall.ENOTDIR,
	21:  syscall.EISDIR,
	22:  syscall.EINVAL,
	23:  syscall.ENFILE,
	24:  syscall.EMFILE,
	25:  syscall.ENOTTY,
	26:  syscall.ETXTBSY,
	27:  syscall.EFBIG,
	28:  syscall.ENOSPC,
	29:  syscall.ESPIPE,
	30:  syscall.EROFS,
	31:  syscall.EMLINK,
	32:  syscall.EPIPE,
	33:  syscall.EDOM,
	34:  syscall.ERANGE,
	35:  syscall.EDEADLK,
	36:  syscall.ENAMETOOLONG,
	37:  syscall.ENOLCK,
	38:  syscall.ENOSYS,
	39:  syscall.ENOTEMPTY,
	40:  syscall.ELOOP,
	61:  syscall.ENOATTR, // Linux ENODATA: a missing extended attribute
	62:  syscall.ETIME,
	71:  syscall.EPROTO,
	74:  syscall.EBADMSG,
	75:  syscall.EOVERFLOW,
	84:  syscall.EILSEQ,
	90:  syscall.EMSGSIZE,
	95:  syscall.ENOTSUP, // Linux EOPNOTSUPP
	98:  syscall.EADDRINUSE,
	104: syscall.ECONNRESET,
	105: syscall.ENOBUFS,
	107: syscall.ENOTCONN,
	110: syscall.ETIMEDOUT,
	111: syscall.ECONNREFUSED,
	113: syscall.EHOSTUNREACH,
	115: syscall.EINPROGRESS,
	116: syscall.ESTALE,
	122: syscall.EDQUOT,
	125: syscall.ECANCELED,
}
