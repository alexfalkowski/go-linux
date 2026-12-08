//go:build linux

package mount_test

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mount"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/stretchr/testify/require"
)

func TestListPaginatesDescendantsInEitherOrder(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	root := test.MountedTree(t)
	nested := filepath.Join(root, "nested")
	deep := filepath.Join(nested, "deep")
	require.NoError(t, os.Mkdir(deep, 0o700))
	test.AttachMount(t, test.Mount(t), nil, deep, deep)

	rootID, _ := test.MountIdentity(t, root)
	nestedID, _ := test.MountIdentity(t, nested)
	deepID, _ := test.MountIdentity(t, deep)
	want := []mount.ID{nestedID, deepID}
	slices.Sort(want)

	for _, order := range []mount.ListOrder{mount.IncreasingID, mount.DecreasingID} {
		options := mount.ListOptions{Parent: rootID, Order: order, Limit: 1}

		ids, err := mount.List(options)
		require.NoError(t, err)
		require.Equal(t, want[:1], ids)

		options.After = ids[0]
		ids, err = mount.List(options)
		require.NoError(t, err)
		require.Equal(t, want[1:], ids)

		options.After = ids[0]
		ids, err = mount.List(options)
		require.NoError(t, err)
		require.Empty(t, ids)
		slices.Reverse(want)
	}
}

func TestStatDescribesAnAttachedMount(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	root := test.MountedTree(t)
	root, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	path := filepath.Join(root, "nested")
	handle, err := mount.Clone(nil, path, 0)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	target := filepath.Join(root, "space in target")
	require.NoError(t, os.Mkdir(target, 0o700))
	require.NoError(t, handle.SetAttributes(mount.AttributeChange{Set: mount.NoExec}))
	test.AttachMount(t, handle, nil, target, target)

	id, legacyID := test.MountIdentity(t, target)
	parentID, legacyParentID := test.MountIdentity(t, root)
	mask := mount.MaskMount | mount.MaskRoot | mount.MaskMountPoint | mount.MaskFilesystemType |
		mount.MaskSuperblock | mount.MaskNamespaceID | mount.MaskSupported

	info, err := mount.Stat(id, mount.StatOptions{Mask: mask})
	require.NoError(t, err)
	require.Equal(t, mask, info.Mask)
	require.Equal(t, mask, info.Supported&mask)
	require.Equal(t, id, info.ID)
	require.Equal(t, legacyID, info.LegacyID)
	require.Equal(t, parentID, info.ParentID)
	require.Equal(t, legacyParentID, info.LegacyParentID)
	require.Equal(t, "/", info.Root)
	require.Equal(t, target, info.MountPoint)
	require.Equal(t, "tmpfs", info.FilesystemType)
	require.Equal(t, test.TmpfsMagic, info.SuperblockMagic)
	require.Equal(t, test.MountNamespaceID(t), info.NamespaceID)
	require.Equal(t, mount.Private, info.Propagation)
	require.True(t, test.MountPathNoExec(t, target), "statfs confirms the requested restriction")
	require.NotZero(t, info.Attributes&uint64(mount.NoExec), "statmount reports the same restriction")
}

func TestStatPreservesFilesystemOptions(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	require.NoError(t, config.SetString("size", "1m"))
	require.NoError(t, config.SetString("mode", "0700"))
	require.NoError(t, config.Create())
	handle, err := config.Mount(0)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)

	mask := mount.MaskMountOptions | mount.MaskFilesystemOptions | mount.MaskUIDMappings | mount.MaskGIDMappings
	info, err := handle.Info(mask)
	require.NoError(t, err)
	require.Equal(t, mount.MaskMountOptions|mount.MaskFilesystemOptions, info.Mask)
	require.Contains(t, info.FilesystemOptions, "size=1024k")
	require.Contains(t, info.FilesystemOptions, "mode=700")
	require.Contains(t, strings.Split(info.MountOptions, ","), "size=1024k")
}

func TestDiscoverySelectsAnotherMountNamespace(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	// The test goroutine leaves its thread locked after unsharing. The enclosing
	// subprocess owns the namespace lifetime and no mount cleanup uses this thread.
	runtime.LockOSThread()
	original, err := namespace.Current(namespace.Mount)
	require.NoError(t, err)
	test.Cleanup(t, original)
	namespaceID := test.MountNamespaceID(t)
	rootID, _ := test.MountIdentity(t, "/")

	require.NoError(t, namespace.Unshare(namespace.Mount))
	currentID, _ := test.MountIdentity(t, "/")
	require.NotEqual(t, rootID, currentID)

	for _, selector := range []mount.NamespaceSelector{{Handle: original}, {ID: namespaceID}} {
		options := mount.ListOptions{Namespace: selector, Limit: 4096}
		ids, err := mount.List(options)
		require.NoError(t, err)
		require.Contains(t, ids, rootID)
		require.NotContains(t, ids, currentID)

		info, err := mount.Stat(rootID, mount.StatOptions{Namespace: selector})
		require.NoError(t, err)
		require.Equal(t, mount.MaskMount, info.Mask)
		require.Equal(t, rootID, info.ID)
	}

	kind, err := original.Type()
	require.NoError(t, err)
	require.Equal(t, namespace.Mount, kind)
}

func TestStatFileGrowsForALongMountPoint(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	component := strings.Repeat("x", 220)
	path := filepath.Join(dir, component, component, component)
	require.NoError(t, os.MkdirAll(path, 0o700))
	test.AttachMount(t, test.Mount(t), nil, path, path)

	file, err := os.Open(path)
	require.NoError(t, err)
	test.Cleanup(t, file)

	info, err := mount.StatFile(file, mount.MaskMountPoint)
	require.NoError(t, err)
	require.Equal(t, mount.MaskMountPoint, info.Mask)
	require.Equal(t, path, info.MountPoint)
}

func TestStatFileIdentifiesTheMountOfAnUnlinkedFileWithoutMovingItsOffset(t *testing.T) {
	file := test.TempFile(t, 0)
	test.WriteAt(t, file, 0, "abcdef")
	id, legacyID := test.MountIdentity(t, file.Name())
	stat := test.FileStatx(t, file, 0)
	_, err := file.Seek(3, io.SeekStart)
	require.NoError(t, err)
	require.NoError(t, os.Remove(file.Name()))

	mask := mount.MaskMount | mount.MaskSuperblock
	info, err := mount.StatFile(file, mask)
	require.NoError(t, err)
	require.Equal(t, mask, info.Mask)
	require.Equal(t, id, info.ID)
	require.Equal(t, legacyID, info.LegacyID)
	require.Equal(t, stat.Dev_major, info.DeviceMajor)
	require.Equal(t, stat.Dev_minor, info.DeviceMinor)

	var remaining [3]byte
	_, err = io.ReadFull(file, remaining[:])
	require.NoError(t, err)
	require.Equal(t, "def", string(remaining[:]))
}

func TestStatFileReturnsOnlyTheRequestedFilesystemType(t *testing.T) {
	file, err := os.Open("/proc/self/status")
	require.NoError(t, err)
	test.Cleanup(t, file)

	info, err := mount.StatFile(file, mount.MaskFilesystemType)
	require.NoError(t, err)
	require.Equal(t, mount.Info{Mask: mount.MaskFilesystemType, FilesystemType: "proc"}, info)
}

func TestStatMountDisappearsFromNamespaceAfterDetach(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	path := t.TempDir()
	handle := test.Mount(t)
	require.NoError(t, handle.Attach(nil, path))

	file, err := os.Open(path)
	require.NoError(t, err)
	test.Cleanup(t, file)
	id, _ := test.MountIdentity(t, path)
	require.NoError(t, mount.Unmount(path, mount.Detach))

	info, err := mount.Stat(id, mount.StatOptions{})
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Zero(t, info)

	mask := mount.MaskMount | mount.MaskMountPoint | mount.MaskNamespaceID
	info, err = mount.StatFile(file, mask)
	require.NoError(t, err)
	require.Equal(t, id, info.ID)
	require.Equal(t, mount.MaskMount, info.Mask)

	_, err = file.Stat()
	require.NoError(t, err, "StatFile leaves the borrowed file usable")
}

func TestHandleInfoReflectsKernelSupportForANeverAttachedMount(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	handle := test.Mount(t)
	mask := mount.MaskMount | mount.MaskFilesystemType

	info, err := handle.Info(mask)
	if err != nil {
		require.ErrorIs(t, err, test.ErrNotExist)
		require.Zero(t, info)
		return
	}
	require.Equal(t, mask, info.Mask)
	require.Equal(t, "tmpfs", info.FilesystemType)

	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)
	id, _ := test.MountIdentity(t, path)
	require.Equal(t, id, info.ID)
}

func TestListRejectsNonMountNamespaceHandles(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	user := test.Namespace(t, namespace.User)
	options := mount.ListOptions{Namespace: mount.NamespaceSelector{Handle: user}}

	ids, err := mount.List(options)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.Nil(t, ids)
}

func TestStatRejectsClosedNamespaceHandles(t *testing.T) {
	ns, err := namespace.Current(namespace.Mount)
	require.NoError(t, err)
	require.NoError(t, ns.Close())
	id, _ := test.MountIdentity(t, "/")
	options := mount.StatOptions{Namespace: mount.NamespaceSelector{Handle: ns}}

	info, err := mount.Stat(id, options)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, info)
}

func TestListRejectsInvalidOptions(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		options mount.ListOptions
	}{
		{name: "negative limit", options: mount.ListOptions{Limit: -1}},
		{name: "limit exceeds maximum", options: mount.ListOptions{Limit: 4097}},
		{name: "legacy parent ID", options: mount.ListOptions{Parent: 42}},
		{name: "legacy cursor ID", options: mount.ListOptions{After: 42}},
		{name: "unknown order", options: mount.ListOptions{Order: 2}},
		{
			name: "both namespace selectors",
			options: mount.ListOptions{
				Namespace: mount.NamespaceSelector{ID: 1, Handle: new(namespace.Handle)},
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ids, err := mount.List(scenario.options)
			test.NoResource(t, ids, err, os.ErrInvalid)
		})
	}
}

func TestStatRejectsLegacyIDs(t *testing.T) {
	info, err := mount.Stat(42, mount.StatOptions{})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, info)
}

func TestStatFileRejectsUnknownMaskBits(t *testing.T) {
	file := test.TempFile(t, 0)

	info, err := mount.StatFile(file, 1<<63)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, info)
}

func TestStatFileRejectsClosedFiles(t *testing.T) {
	file, err := os.Open(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, file.Close())

	info, err := mount.StatFile(file, 0)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, info)
}
