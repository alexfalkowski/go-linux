//go:build linux

package test

import (
	"encoding/binary"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/mount"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// StatmountOptionsOffset is the fixed header position of the array offset.
const StatmountOptionsOffset = 132

// StatmountOptionCountOffset is the fixed header position of the array count.
const StatmountOptionCountOffset = 128

// TmpfsMagic identifies the tmpfs superblock type.
const TmpfsMagic = uint64(unix.TMPFS_MAGIC)

// MountIdentity uses statx to distinguish the unique and reusable mount IDs.
func MountIdentity(t *testing.T, path string) (mount.ID, uint32) {
	t.Helper()

	var unique, legacy unix.Statx_t
	require.NoError(t, unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_MNT_ID_UNIQUE, &unique))
	require.NotZero(t, unique.Mask&unix.STATX_MNT_ID_UNIQUE)
	require.NoError(t, unix.Statx(unix.AT_FDCWD, path, 0, unix.STATX_MNT_ID, &legacy))
	require.NotZero(t, legacy.Mask&unix.STATX_MNT_ID)
	return mount.ID(unique.Mnt_id), uint32(legacy.Mnt_id) //nolint:gosec // Linux legacy mount IDs are 32 bits.
}

// MountPathNoExec observes the mount's execution restriction through statfs.
func MountPathNoExec(t *testing.T, path string) bool {
	t.Helper()

	var stat unix.Statfs_t
	require.NoError(t, unix.Statfs(path, &stat))
	return stat.Flags&unix.ST_NOEXEC != 0
}

// MountNamespaceID independently observes the mount namespace ID through nsfs.
func MountNamespaceID(t *testing.T) mount.NamespaceID {
	t.Helper()

	file, err := os.Open("/proc/thread-self/ns/mnt")
	require.NoError(t, err)
	defer file.Close()

	var id uint64
	FileControl(t, file, func(fd uintptr) {
		var err error
		id, err = unix.IoctlGetUint64(int(fd), unix.NS_GET_MNTNS_ID)
		require.NoError(t, err)
	})
	return mount.NamespaceID(id)
}

// StatmountFixture builds a native-endian response using the Linux 7.0 layout.
func StatmountFixture(size, offset, count uint32, text string) []byte {
	const headerSize = 512
	buffer := make([]byte, headerSize+len(text))
	binary.NativeEndian.PutUint32(buffer, size)
	binary.NativeEndian.PutUint32(buffer[128:], count)
	binary.NativeEndian.PutUint32(buffer[132:], offset)
	copy(buffer[headerSize:], text)
	return buffer
}
