//go:build linux

package test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/mount"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// MountFilesystemConfig opens a context for a fixture that needs filesystem
// support beyond tmpfs. Call inside MountNamespace so it reports missing
// support according to the selected profile.
func MountFilesystemConfig(t *testing.T, filesystem string) *mount.Config {
	t.Helper()

	config, err := mount.Open(filesystem)
	if errors.Is(err, unix.ENODEV) {
		t.Skipf("kernel support for %s is unavailable: %v", filesystem, err)
	}
	require.NoError(t, err)
	Cleanup(t, config)
	return config
}

// MountAttributesName describes a supported restriction mask in test output.
func MountAttributesName(attributes mount.Attributes) string {
	var names []string
	for _, attribute := range []struct {
		name string
		bit  mount.Attributes
	}{
		{name: "read only", bit: mount.ReadOnly},
		{name: "no set-ID", bit: mount.NoSUID},
		{name: "no devices", bit: mount.NoDev},
		{name: "no execution", bit: mount.NoExec},
	} {
		if attributes&attribute.bit != 0 {
			names = append(names, attribute.name)
		}
	}

	if len(names) == 0 {
		return "no restrictions"
	}
	return strings.Join(names, ", ")
}

// MountIsTmpfs independently identifies a fixture mount through its descriptor.
func MountIsTmpfs(t *testing.T, fd int) bool {
	t.Helper()

	var stat unix.Statfs_t
	require.NoError(t, unix.Fstatfs(fd, &stat))
	return stat.Type == unix.TMPFS_MAGIC
}

// PathIsTmpfs independently identifies a filesystem after handle closure.
func PathIsTmpfs(t *testing.T, path string) bool {
	t.Helper()
	var stat unix.Statfs_t
	require.NoError(t, unix.Statfs(path, &stat))
	return stat.Type == unix.TMPFS_MAGIC
}

// FilesystemCapacity observes a mounted filesystem's capacity in bytes.
func FilesystemCapacity(t *testing.T, path string) uint64 {
	t.Helper()

	var stat unix.Statfs_t
	require.NoError(t, unix.Statfs(path, &stat))
	require.Positive(t, stat.Bsize)
	return stat.Blocks * uint64(stat.Bsize) //nolint:gosec // The block size is positive.
}

// MountOpenError independently observes fsopen's errno, closing any acquisition.
func MountOpenError(name string) error {
	fd, err := unix.Fsopen(name, unix.FSOPEN_CLOEXEC)
	if err != nil {
		return err
	}
	unix.Close(fd)
	return nil
}

// MountCloneError independently observes open_tree's errno, closing any acquisition.
func MountCloneError(path string) error {
	fd, err := unix.OpenTree(unix.AT_FDCWD, path, unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC)
	if err != nil {
		return err
	}
	unix.Close(fd)
	return nil
}

// MountUnmountError independently observes umount2's errno for a missing path.
func MountUnmountError(path string) error {
	return unix.Unmount(path, 0)
}

// AttachMount attaches a handle and registers unmount before directory cleanup.
// absolute is the resolved target used only for fixture cleanup.
// Call only inside MountNamespace.
func AttachMount(t *testing.T, handle *mount.Handle, dir *os.File, path, absolute string) {
	t.Helper()

	require.NoError(t, handle.Attach(dir, path))
	t.Cleanup(func() {
		require.NoError(t, mount.Unmount(absolute, mount.Detach))
	})
}

// MountedTree creates an isolated tmpfs tree with a child mount at nested.
// nested/value contains "lower" underneath that child and "upper" within it.
// Cleanup unmounts both trees before removing their temporary directories.
// Call only inside MountNamespace.
func MountedTree(t *testing.T) string {
	t.Helper()

	path := t.TempDir()
	AttachMount(t, Mount(t), nil, path, path)
	nested := filepath.Join(path, "nested")
	require.NoError(t, os.Mkdir(nested, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(nested, "value"), []byte("lower"), 0o600))

	AttachMount(t, Mount(t), nil, nested, nested)
	require.NoError(t, os.WriteFile(filepath.Join(nested, "value"), []byte("upper"), 0o600))
	return path
}

// ClonedMount attaches a detached copy at a temporary path and registers cleanup
// for the handle, attachment, and directory. Call only inside MountNamespace.
func ClonedMount(t *testing.T, source string, flags mount.CloneFlags) (*mount.Handle, string) {
	t.Helper()

	handle, err := mount.Clone(nil, source, flags)
	require.NoError(t, err)
	Cleanup(t, handle)
	path := t.TempDir()
	AttachMount(t, handle, nil, path, path)
	return handle, path
}

// QueueMountDiagnostics fills the real kernel diagnostic queue without draining
// it. This ABI fixture verifies the queue's bounded ordering independently of
// Config's automatic error collection; ordinary callers use SetFlag instead.
func QueueMountDiagnostics(t *testing.T, fd, count int) {
	t.Helper()

	for index := range count {
		require.ErrorIs(t, unix.FsconfigSetFlag(fd, fmt.Sprintf("unknown%d", index)), unix.EINVAL)
	}
}
