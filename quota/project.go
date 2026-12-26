//go:build linux

package quota

import (
	"os"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/file"
	"golang.org/x/sys/unix"
)

// ProjectUsage reads the bytes and inodes charged to projectID on the
// filesystem containing f. A regular file or directory can identify the
// filesystem. The query includes charges for files that are still open after
// their last link is removed. A zero result can also represent an unused ID.
//
// The file must be on a writable mount with project accounting enabled.
// Linux requires CAP_SYS_ADMIN in the initial user namespace. The query may
// block on filesystem activity. The caller owns f and its offset is preserved.
//
// On error, ProjectUsage returns zero Usage and an [os.PathError]. A nil or
// zero file matches [os.ErrInvalid], a closed file matches [os.ErrClosed],
// and syscall errors retain the kernel errno.
func ProjectUsage(f *os.File, projectID uint32) (Usage, error) {
	const op = "quotactl_fd"
	if file.IsNilOrZero(f) {
		return Usage{}, &os.PathError{Op: op, Err: os.ErrInvalid}
	}

	conn, err := f.SyscallConn()
	if err != nil {
		return Usage{}, &os.PathError{Op: op, Path: f.Name(), Err: err}
	}

	var record quotaBlock
	var callErr unix.Errno
	query := func(fd uintptr) {
		_, _, callErr = unix.Syscall6(unix.SYS_QUOTACTL_FD, fd, getProjectQuota,
			uintptr(projectID), uintptr(unsafe.Pointer(&record)), 0, 0)
	}
	if err := conn.Control(query); err != nil {
		// RawConn.Control reports descriptor closure through a private Go error.
		return Usage{}, &os.PathError{Op: op, Path: f.Name(), Err: os.ErrClosed}
	}
	if callErr != 0 {
		return Usage{}, &os.PathError{Op: op, Path: f.Name(), Err: callErr}
	}

	return Usage{UsedBytes: record.usedBytes, UsedInodes: record.usedInodes}, nil
}

// Usage is the filesystem's current charge to a project.
type Usage struct {
	// UsedBytes is the space charged by the filesystem, in bytes. Charges
	// reflect filesystem allocation and may include reservations.
	UsedBytes uint64
	// UsedInodes is the number of inodes charged by the filesystem.
	UsedInodes uint64
}

// getProjectQuota is QCMD(Q_GETQUOTA, PRJQUOTA) from linux/quota.h.
const getProjectQuota = (0x800007 << 8) | 2

// quotaBlock matches Linux if_dqblk. The limits use different units from
// dqb_curspace, which the kernel reports directly in bytes.
type quotaBlock struct {
	blockHardLimit uint64
	blockSoftLimit uint64
	usedBytes      uint64
	inodeHardLimit uint64
	inodeSoftLimit uint64
	usedInodes     uint64
	blockTime      uint64
	inodeTime      uint64
	valid          uint32
	_              uint32
}
