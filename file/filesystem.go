//go:build linux

package file

import (
	"os"

	"golang.org/x/sys/unix"
)

// StatFS reads statistics for the mounted filesystem containing f using
// [fstatfs(2)]. A regular file, directory, or Path handle can identify it.
// The counts and flags describe the mount at the time of the call and can
// change before a later allocation.
//
// The file remains caller-owned and its offset is preserved. A nil or zero
// file matches os.ErrInvalid and a closed file matches os.ErrClosed. Errors
// use *os.PathError, preserve errno, and return zero FilesystemStats. The
// call may block without a deadline.
//
// [fstatfs(2)]: https://man7.org/linux/man-pages/man2/statfs.2.html
func StatFS(f *os.File) (FilesystemStats, error) {
	if f == nil || *f == (os.File{}) {
		return FilesystemStats{}, &os.PathError{Op: "fstatfs", Err: os.ErrInvalid}
	}

	var stat unix.Statfs_t
	read := func(fd int) error {
		return unix.Fstatfs(fd, &stat)
	}
	if err := control(f, read); err != nil {
		return FilesystemStats{}, &os.PathError{Op: "fstatfs", Path: f.Name(), Err: err}
	}

	return FilesystemStats{
		Blocks:          stat.Blocks,
		FreeBlocks:      stat.Bfree,
		AvailableBlocks: stat.Bavail,
		BlockSize:       stat.Bsize,
		FragmentSize:    stat.Frsize,
		Inodes:          stat.Files,
		FreeInodes:      stat.Ffree,
		Flags:           FilesystemFlags(stat.Flags),
	}, nil
}

// FilesystemStats holds the space and inode counts and mount state reported
// by Linux. The filesystem determines which counts it supplies. Block counts
// use FragmentSize as their unit.
type FilesystemStats struct {
	// Blocks is the total number of data blocks.
	Blocks uint64
	// FreeBlocks counts all free data blocks, including those reserved for privileged users.
	FreeBlocks uint64
	// AvailableBlocks is the number of free blocks available to unprivileged users.
	AvailableBlocks uint64
	// BlockSize is the optimal I/O transfer size in bytes.
	BlockSize int64
	// FragmentSize is the size in bytes of one block in the reported counts.
	FragmentSize int64
	// Inodes is the total inode count reported by the filesystem.
	Inodes uint64
	// FreeInodes is the free inode count reported by the filesystem.
	FreeInodes uint64
	// Flags holds the mount flags reported by Linux, including unknown bits.
	Flags FilesystemFlags
}

// IsReadOnly reports whether the mount was read-only at the time of StatFS.
// A false result does not guarantee permission to write.
func (s FilesystemStats) IsReadOnly() bool {
	return s.Flags&FilesystemReadOnly != 0
}

// FilesystemFlags is the fstatfs mount flag mask.
type FilesystemFlags int64

// FilesystemReadOnly indicates a read-only mount (ST_RDONLY).
const FilesystemReadOnly FilesystemFlags = unix.ST_RDONLY
