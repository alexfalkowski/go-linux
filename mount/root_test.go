//go:build linux

package mount_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mount"
	"github.com/stretchr/testify/require"
)

func TestFchrootRejectsNilAndClosedDirectories(t *testing.T) {
	err := mount.Fchroot(nil)
	require.ErrorIs(t, err, os.ErrInvalid)
	var failure *os.SyscallError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, "fchroot", failure.Syscall)

	dir, err := os.Open(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, dir.Close())
	require.ErrorIs(t, mount.Fchroot(dir), os.ErrClosed)
}

func TestFchrootUsesOpenDirectoryAfterRename(t *testing.T) {
	test.RequireFchrootKernel(t)

	oldRoot, err := os.Stat("/")
	require.NoError(t, err)
	if !test.RootActivationNamespace(t) {
		parentRoot, err := os.Stat("/")
		require.NoError(t, err)
		require.True(t, os.SameFile(oldRoot, parentRoot), "parent root must retain its identity")
		return
	}

	require.NoError(t, os.Mkdir("rootfs", 0o700))
	// The instrumented child needs a temporary directory when it exits.
	require.NoError(t, os.Mkdir("rootfs/tmp", 0o700))
	require.NoError(t, os.WriteFile("rootfs/contents", []byte("prepared root"), 0o600))
	prepared, err := os.Stat("rootfs")
	require.NoError(t, err)

	regular, err := os.Open("rootfs/contents")
	require.NoError(t, err)
	test.Cleanup(t, regular)
	require.ErrorIs(t, mount.Fchroot(regular), test.ErrNotDirectory)
	_, err = regular.Stat()
	require.NoError(t, err, "failed root change leaves the file open")
	active, err := os.Stat("/")
	require.NoError(t, err)
	require.True(t, os.SameFile(oldRoot, active), "failed root change leaves the root in place")

	require.Equal(t, "prepared root\n", test.ExampleOutput(t, ExampleFchroot))

	active, err = os.Stat("/")
	require.NoError(t, err)
	require.True(t, os.SameFile(prepared, active), "new root must be the directory opened before the rename")
}

func TestPivotRootReturnsBothPathsAndPreservesLookupError(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	newRoot := t.TempDir()
	putOld := filepath.Join(newRoot, "old-root")

	err := mount.PivotRoot(newRoot, putOld)
	require.ErrorIs(t, err, test.ErrNotExist)
	var failure *os.LinkError
	require.ErrorAs(t, err, &failure)
	require.Equal(t, newRoot, failure.New)
	require.Equal(t, putOld, failure.Old)
}

func TestPivotRootActivatesPreparedRootInChild(t *testing.T) {
	oldRoot, err := os.Stat("/")
	require.NoError(t, err)
	if !test.RootActivationNamespace(t) {
		parentRoot, err := os.Stat("/")
		require.NoError(t, err)
		require.True(t, os.SameFile(oldRoot, parentRoot))
		return
	}

	require.NoError(t, os.Mkdir("rootfs", 0o700))
	handle := test.Mount(t)
	require.NoError(t, handle.Attach(nil, "rootfs"))
	require.NoError(t, handle.Close())
	require.NoError(t, os.Mkdir("rootfs/old-root", 0o700))
	// The instrumented child needs a temporary directory when it exits.
	require.NoError(t, os.Mkdir("rootfs/tmp", 0o700))
	require.NoError(t, os.WriteFile("rootfs/contents", []byte("prepared root"), 0o600))
	prepared, err := os.Stat("rootfs")
	require.NoError(t, err)
	oldRootReference, err := os.OpenRoot("/")
	require.NoError(t, err)
	test.Cleanup(t, oldRootReference)

	require.Equal(t, "/\n", test.ExampleOutput(t, ExamplePivotRoot))

	cwd, err := os.Getwd()
	require.NoError(t, err)
	require.Equal(t, "/", cwd)
	active, err := os.Stat("/")
	require.NoError(t, err)
	require.True(t, os.SameFile(prepared, active))
	contents, err := os.ReadFile("/contents")
	require.NoError(t, err)
	require.Equal(t, "prepared root", string(contents))
	_, err = os.Stat("/old-root")
	require.ErrorIs(t, err, os.ErrNotExist)
	retained, err := oldRootReference.Stat(".")
	require.NoError(t, err)
	require.True(t, os.SameFile(oldRoot, retained))
}
