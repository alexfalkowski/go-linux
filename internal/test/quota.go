//go:build linux

package test

import (
	"encoding/binary"
	"os"
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	// Linux fs.h ioctl encodings on amd64 and arm64.
	getFSAttributes         = 0x801c581f
	setFSAttributes         = 0x401c5820
	inheritProjectAttribute = 0x00000200

	// Linux quota.h and dqblk_xfs.h define QCMD(Q_XGETQUOTA, PRJQUOTA).
	getProjectDiskQuota = 0x00580302
	diskQuotaVersion    = 1
	projectDiskQuota    = 1 << 1
	quotaBasicBlockSize = 512
)

type fsAttributes struct {
	flags         uint32
	extentSize    uint32
	nextents      uint32
	projectID     uint32
	cowExtentSize uint32
	_             [8]byte
}

// SetDirectoryProject assigns a project to dir and enables project inheritance
// for files and directories created beneath it. It borrows dir.
func SetDirectoryProject(t *testing.T, dir *os.File, projectID uint32) {
	t.Helper()

	var attributes fsAttributes
	var getErr, setErr unix.Errno
	FileControl(t, dir, func(fd uintptr) {
		_, _, getErr = unix.Syscall(unix.SYS_IOCTL, fd, getFSAttributes, uintptr(unsafe.Pointer(&attributes)))
		if getErr != 0 {
			return
		}
		attributes.flags |= inheritProjectAttribute
		attributes.projectID = projectID
		_, _, setErr = unix.Syscall(unix.SYS_IOCTL, fd, setFSAttributes, uintptr(unsafe.Pointer(&attributes)))
	})
	require.Zero(t, getErr, "FS_IOC_FSGETXATTR: %v", getErr)
	require.Zero(t, setErr, "FS_IOC_FSSETXATTR: %v", setErr)
}

// ReportProjectQuota borrows file and returns the project's charged bytes and
// inodes through the Linux fs_disk_quota reporting ABI.
func ReportProjectQuota(t *testing.T, file *os.File, projectID uint32) (bytes uint64, inodes uint64) {
	t.Helper()

	// fs_disk_quota uses 512-byte basic blocks and has different usage
	// offsets from the generic if_dqblk query.
	var report [112]byte
	var callErr unix.Errno
	FileControl(t, file, func(fd uintptr) {
		_, _, callErr = unix.Syscall6(unix.SYS_QUOTACTL_FD, fd, getProjectDiskQuota, uintptr(projectID), uintptr(unsafe.Pointer(&report)), 0, 0)
	})
	require.Zero(t, callErr, "Q_XGETQUOTA: %v", callErr)
	require.EqualValues(t, diskQuotaVersion, report[0], "report version")
	require.EqualValues(t, projectDiskQuota, report[1], "report quota type")
	require.Equal(t, projectID, binary.NativeEndian.Uint32(report[4:8]), "report project ID")

	blocks := binary.NativeEndian.Uint64(report[40:48])
	inodes = binary.NativeEndian.Uint64(report[48:56])
	return blocks * quotaBasicBlockSize, inodes
}
