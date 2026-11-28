//go:build linux

package test

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const mountNamespaceSkipped = "isolated mount prerequisite unavailable"

type mountNamespaceMode uint8

const (
	mappedMountNamespace mountNamespaceMode = iota
	privilegedMountNamespace
	rootActivationNamespace
)

// MountNamespace runs the current top-level test in a private user/mount
// namespace subprocess. It returns true only in that child; the parent checks
// its result and returns false. Known unavailable prerequisites skip only in
// optional mode; required mode fails. Call before creating any mount resources.
func MountNamespace(t *testing.T) bool {
	t.Helper()
	return mountNamespace(t, mappedMountNamespace)
}

// PrivilegedMountNamespace retains the invoking user's credentials in a private
// mount namespace for fixtures that need to create nonidentity ID mappings.
func PrivilegedMountNamespace(t *testing.T) bool {
	t.Helper()
	return mountNamespace(t, privilegedMountNamespace)
}

// RootActivationNamespace runs a private mapped mount child with a working
// directory owned by the parent, so only the parent cleans up that directory
// after the child changes its root.
func RootActivationNamespace(t *testing.T) bool {
	t.Helper()
	return mountNamespace(t, rootActivationNamespace)
}

func mountNamespace(t *testing.T, mode mountNamespaceMode) bool {
	t.Helper()

	const prefix = "mount-isolated="
	if argument := os.Args[len(os.Args)-1]; strings.HasPrefix(argument, prefix) {
		enterMountNamespace(t, strings.TrimPrefix(argument, prefix))
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)

	if options.Profile != "namespaces" {
		t.Skip("mount integration requires profile=namespaces; add required=true to require its prerequisites")
	}

	before, err := os.Readlink("/proc/self/ns/mnt")
	require.NoError(t, err)
	t.Cleanup(func() {
		after, err := os.Readlink("/proc/self/ns/mnt")
		require.NoError(t, err)
		require.Equal(t, before, after, "parent namespace must remain unchanged")
	})

	ctx, command := Command(t, t.Name(), "-test.v", "--", prefix+before)
	var operation string
	if mode == privilegedMountNamespace {
		operation = "clone(mount)"
		command.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWNS}
	} else {
		operation = "clone(user,mount)+uid/gid-mapping"
		command.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
		}
	}
	if mode == rootActivationNamespace {
		command.Dir = t.TempDir()
		command.Env = append(command.Environ(), "TMPDIR=/tmp")
	}

	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "isolated mount test exceeded its time bound")

	if namespaceStartUnavailable(err) {
		reason := "profile=namespaces operation=" + operation + "; prerequisite=permitted namespaces/mappings/quota: " + err.Error()
		require.False(t, options.Required(), reason)

		t.Skip(reason)
	}

	require.NoError(t, err, "isolated mount test: %s", output)
	if strings.Contains(string(output), mountNamespaceSkipped) {
		require.False(t, options.Required(), string(output))

		t.Skip(string(output))
	}
	require.Contains(t, string(output), "verified isolated mount operations")

	t.Log(string(output))
	return false
}

func namespaceStartUnavailable(err error) bool {
	return errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOSPC)
}

// NetworkNamespace runs the current test in a bounded child with private user
// and network namespaces. It follows MountNamespace's profile/required policy;
// true means only the child may perform network mutations. No thread in the
// parent enters another namespace.
func NetworkNamespace(t *testing.T) bool {
	t.Helper()

	const prefix = "network-isolated="
	if argument := os.Args[len(os.Args)-1]; strings.HasPrefix(argument, prefix) {
		current, err := os.Readlink("/proc/self/ns/net")
		require.NoError(t, err)
		require.NotEqual(t, strings.TrimPrefix(argument, prefix), current, "network mutations require a private namespace")
		require.Zero(t, os.Getuid(), "child must have its requested user mapping")
		t.Cleanup(func() {
			if !t.Failed() {
				t.Log("verified isolated network operations")
			}
		})
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		t.Skip("network integration requires profile=namespaces; add required=true to require its prerequisites")
	}
	before, err := os.Readlink("/proc/self/ns/net")
	require.NoError(t, err)
	t.Cleanup(func() {
		after, err := os.Readlink("/proc/self/ns/net")
		require.NoError(t, err)
		require.Equal(t, before, after, "parent network namespace must remain unchanged")
	})

	ctx, command := Command(t, t.Name(), "-test.v", "--", prefix+before)
	command.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "isolated network test exceeded its time bound")
	unavailable := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOSPC)
	if unavailable {
		reason := "profile=namespaces operation=clone(user,network)+uid/gid-mapping; prerequisite=permitted namespaces/mappings/quota: " + err.Error()
		require.False(t, options.Required(), reason)
		t.Skip(reason)
	}
	require.NoError(t, err, "isolated network test: %s", output)
	require.Contains(t, string(output), "verified isolated network operations")
	t.Log(string(output))
	return false
}

// NamespaceProcess runs a namespace API scenario in a bounded child with a
// private mapped user namespace. The child alone may change thread membership;
// operation failures after startup always fail. It uses the existing namespace
// profile and required-prerequisite policy without probing by changing a parent
// thread. Assertions about individual facilities belong to the caller.
func NamespaceProcess(t *testing.T) bool {
	t.Helper()
	const marker = "namespace-isolated"
	if os.Args[len(os.Args)-1] == marker {
		require.Zero(t, os.Getuid(), "child must have its requested user mapping")
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		t.Skip("namespace transitions require profile=namespaces; add required=true to require prerequisites")
	}

	ctx, command := Command(t, t.Name(), "-test.v", "--", marker)
	command.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "namespace scenario exceeded its time bound")
	unavailable := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.ENOSPC)
	if unavailable {
		reason := "profile=namespaces operation=clone(user)+uid/gid-mapping; prerequisite=permitted namespaces/mappings/quota: " + err.Error()
		require.False(t, options.Required(), reason)
		t.Skip(reason)
	}
	require.NoError(t, err, "isolated namespace scenario: %s", output)
	t.Log(string(output))
	return false
}

func mountPrerequisite(t *testing.T, operation string, err error) {
	t.Helper()
	unavailable := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS)
	if unavailable {
		t.Skipf("operation=%s: %v; prerequisite=applicable CAP_SYS_ADMIN and permitted mount syscalls; profile=namespaces", operation, err)
	}
	require.NoError(t, err, "prerequisite operation=%s", operation)
}

func enterMountNamespace(t *testing.T, parent string) {
	t.Helper()

	current, err := os.Readlink("/proc/self/ns/mnt")
	require.NoError(t, err)
	require.NotEqual(t, parent, current, "mount mutations must stay in a separate namespace")
	require.Zero(t, os.Getuid(), "child must have its requested user mapping")

	t.Cleanup(func() {
		if t.Skipped() {
			t.Log(mountNamespaceSkipped)
		} else if !t.Failed() {
			t.Log("verified isolated mount operations")
		}
	})

	// This legacy call changes only fixture propagation, never mounts a
	// filesystem as a substitute for the library's modern operations.
	mountPrerequisite(t, "private propagation", unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""))
	fd, err := unix.Fsopen("tmpfs", unix.FSOPEN_CLOEXEC)
	mountPrerequisite(t, "fsopen(tmpfs)", err)

	require.NoError(t, unix.Close(fd))
}
