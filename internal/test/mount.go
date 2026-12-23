//go:build linux

package test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/mount"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// RequireFchrootKernel skips hosted namespace coverage on kernels older than
// Linux 7.3. Pinned-kernel runs must exercise the syscall.
func RequireFchrootKernel(t *testing.T) {
	t.Helper()

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		return
	}

	requireKernelMinor(t, options, 3)
}

// RequireLinux74 allows older managed hosts to omit Linux 7.4 operations.
func RequireLinux74(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	requireKernelMinor(t, options, 4)
}

func requireKernelMinor(t *testing.T, options testenv.Options, minimum int) {
	t.Helper()
	if options.Kernel != testenv.ObserveHostKernel {
		return
	}
	var uname unix.Utsname
	require.NoError(t, unix.Uname(&uname))
	release := unix.ByteSliceToString(uname.Release[:])
	var major, minor int
	_, err := fmt.Sscanf(release, "%d.%d", &major, &minor)
	require.NoError(t, err, "read major and minor versions from Linux %s", release)

	if major < 7 || (major == 7 && minor < minimum) {
		t.Skipf("requires Linux 7.%d or later, running %s", minimum, release)
	}
}

// MountAtime independently reads the mount access-time policy from statfs.
func MountAtime(t *testing.T, path string) (mount.AtimeMode, bool) {
	t.Helper()

	// Linux include/linux/statfs.h.
	const noAtime, noDirectoryAtime, relativeAtime = 0x0400, 0x0800, 0x1000
	var stat unix.Statfs_t
	require.NoError(t, unix.Statfs(path, &stat))

	var mode mount.AtimeMode
	switch {
	case stat.Flags&noAtime != 0:
		mode = mount.NoAtime
	case stat.Flags&relativeAtime != 0:
		mode = mount.RelativeAtime
	default:
		mode = mount.StrictAtime
	}
	return mode, stat.Flags&noDirectoryAtime != 0
}

// MountIDMapNamespace owns a user namespace that maps its UID/GID zero to the
// supplied IDs. The fixture process exits before the owner is returned.
func MountIDMapNamespace(t *testing.T, uid, gid int) *namespace.Handle {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "cat")
	command.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: uid, Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: gid, Size: 1}},
	}
	input, err := startWithInput(t, command)
	if err != nil {
		if namespaceStartUnavailable(err) {
			t.Skipf("profile=namespaces operation=clone(user)+uid/gid-mapping; prerequisite=permitted namespaces/mappings/quota: %v", err)
		}
		require.NoError(t, err, "start ID-mapping user namespace")
	}
	user := OpenNamespace(t, NamespacePath(command.Process.Pid, "user"))
	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())
	return user
}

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

	stat := FilesystemStat(t, path)
	require.Positive(t, stat.Frsize)
	return stat.Blocks * uint64(stat.Frsize) //nolint:gosec // The fragment size is positive.
}

// FilesystemStat independently observes a mounted filesystem through its path.
func FilesystemStat(t *testing.T, path string) unix.Statfs_t {
	t.Helper()

	var stat unix.Statfs_t
	require.NoError(t, unix.Statfs(path, &stat))
	return stat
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

// PinMountNamespace binds a younger mount namespace over an ordinary file
// in the isolated fixture. Binding the fixture's own namespace would loop.
func PinMountNamespace(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("underlying"), 0o600))
	var pin *os.File
	acquire := func() {
		require.NoError(t, namespace.Unshare(namespace.Mount))
		pin = OpenFile(t, "/proc/thread-self/ns/mnt")
	}
	LockedThread(t, acquire)
	require.NotNil(t, pin)
	source := fmt.Sprintf("/proc/self/fd/%d", pin.Fd())
	require.NoError(t, unix.Mount(source, path, "", unix.MS_BIND, ""))
	t.Cleanup(func() { require.NoError(t, unix.Unmount(path, unix.MNT_DETACH)) })
}
