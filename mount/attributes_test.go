//go:build linux

package mount_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/file"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mount"
	"github.com/alexfalkowski/go-linux/v2/namespace"
	"github.com/stretchr/testify/require"
)

func TestMountAttributeOperationsRejectInvalidSelectors(t *testing.T) {
	var handle mount.Handle

	require.ErrorIs(t, handle.SetAtime(mount.AtimeChange{Mode: 255}), os.ErrInvalid)
	require.ErrorIs(t, handle.SetAtime(mount.AtimeChange{Directory: 255}), os.ErrInvalid)
	require.ErrorIs(t, handle.SetAtime(mount.AtimeChange{Scope: 255}), os.ErrInvalid)
	require.ErrorIs(t, mount.SetPropagation(nil, "/", 0, mount.MountOnly), os.ErrInvalid)
	require.ErrorIs(t, mount.SetPropagation(nil, "/", mount.Shared|mount.Slave, mount.MountOnly), os.ErrInvalid)
	require.ErrorIs(t, mount.SetPropagation(nil, "/", mount.Private, 255), os.ErrInvalid)
	require.ErrorIs(t, mount.SetPropagation(nil, "", mount.Private, mount.MountOnly), os.ErrInvalid)
	require.ErrorIs(t, handle.SetIDMap(nil, mount.MountOnly), os.ErrInvalid)
}

func TestMountPathPropagationRejectsClosedLookupFile(t *testing.T) {
	directory := test.OpenFile(t, t.TempDir())
	require.NoError(t, directory.Close())

	require.ErrorIs(t, mount.SetPropagation(directory, "", mount.Private, mount.MountOnly), os.ErrClosed)
}

func TestMountAtimeChangesPreserveIndependentPolicies(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	handle := test.Mount(t)
	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)
	require.NoError(t, handle.SetAttributes(mount.AttributeChange{Set: mount.NoExec}))

	for _, change := range []struct {
		name             string
		options          mount.AtimeChange
		mode             mount.AtimeMode
		noDirectoryAtime bool
	}{
		{name: "disable access times", options: mount.AtimeChange{Mode: mount.NoAtime}, mode: mount.NoAtime},
		{name: "disable directory access times independently", options: mount.AtimeChange{Directory: mount.NoDirectoryAtime}, mode: mount.NoAtime, noDirectoryAtime: true},
		{name: "select relative access times", options: mount.AtimeChange{Mode: mount.RelativeAtime}, mode: mount.RelativeAtime, noDirectoryAtime: true},
		{name: "select strict access times and clear the override", options: mount.AtimeChange{Mode: mount.StrictAtime, Directory: mount.UpdateDirectoryAtime}, mode: mount.StrictAtime},
	} {
		require.NoError(t, handle.SetAtime(change.options), change.name)

		mode, noDirectoryAtime := test.MountAtime(t, path)
		require.Equal(t, change.mode, mode, change.name)
		require.Equal(t, change.noDirectoryAtime, noDirectoryAtime, change.name)
		require.True(t, test.MountPathNoExec(t, path), change.name)
	}
}

func TestMountAtimeTreeChangesIncludeNestedMounts(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	source := test.MountedTree(t)
	handle, path := test.ClonedMount(t, source, mount.Recursive)
	nested := filepath.Join(path, "nested")
	before, _ := test.MountAtime(t, nested)
	require.NotEqual(t, mount.NoAtime, before)

	require.NoError(t, handle.SetAtime(mount.AtimeChange{Mode: mount.NoAtime, Scope: mount.MountTree}))

	parentMode, _ := test.MountAtime(t, path)
	nestedMode, _ := test.MountAtime(t, nested)
	require.Equal(t, mount.NoAtime, parentMode)
	require.Equal(t, mount.NoAtime, nestedMode)
}

func TestMountPropagationScopeControlsNestedMounts(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	source := test.MountedTree(t)
	handle, path := test.ClonedMount(t, source, mount.Recursive)
	root := test.OpenFile(t, path)
	nested := test.OpenFile(t, filepath.Join(path, "nested"))

	require.NoError(t, handle.SetPropagation(mount.Shared, mount.MountTree))
	parentInfo, err := mount.StatFile(root, mount.MaskMount)
	require.NoError(t, err)
	nestedInfo, err := mount.StatFile(nested, mount.MaskMount)
	require.NoError(t, err)
	require.NotZero(t, parentInfo.PeerGroup)
	require.NotZero(t, nestedInfo.PeerGroup)

	require.NoError(t, mount.SetPropagation(root, "", mount.Private, mount.MountOnly))
	parentInfo, err = mount.StatFile(root, mount.MaskMount)
	require.NoError(t, err)
	nestedInfo, err = mount.StatFile(nested, mount.MaskMount)
	require.NoError(t, err)
	require.Equal(t, mount.Private, parentInfo.Propagation)
	require.Equal(t, mount.Shared, nestedInfo.Propagation)

	require.NoError(t, mount.SetPropagation(nil, path, mount.Private, mount.MountTree))
	nestedInfo, err = mount.StatFile(nested, mount.MaskMount)
	require.NoError(t, err)
	require.Equal(t, mount.Private, nestedInfo.Propagation)
}

func TestMountIDMapTranslatesFileOwnershipAfterNamespaceClose(t *testing.T) {
	if !test.PrivilegedMountNamespace(t) {
		return
	}

	const mappedUID, mappedGID = 60000, 60001
	source, target := test.MountedTree(t), t.TempDir()
	handle, err := mount.Clone(nil, source, mount.Recursive)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	user := test.MountIDMapNamespace(t, mappedUID, mappedGID)

	require.NoError(t, handle.SetIDMap(user, mount.MountTree))
	require.Equal(t, namespace.User, test.Value(t, user.Type))
	require.NoError(t, user.Close())
	test.AttachMount(t, handle, nil, target, target)

	const ownership = file.MaskUID | file.MaskGID
	const nestedFile = "nested/value"
	original := test.OpenFile(t, filepath.Join(source, nestedFile))
	originalMetadata, err := file.Stat(original, ownership)
	require.NoError(t, err)
	mapped := test.OpenFile(t, filepath.Join(target, nestedFile))
	mappedMetadata, err := file.Stat(mapped, ownership)
	require.NoError(t, err)
	require.Equal(t, ownership, originalMetadata.Mask&ownership)
	require.Equal(t, ownership, mappedMetadata.Mask&ownership)
	require.Zero(t, originalMetadata.UID)
	require.Zero(t, originalMetadata.GID)
	require.Equal(t, uint32(mappedUID), mappedMetadata.UID)
	require.Equal(t, uint32(mappedGID), mappedMetadata.GID)
	data, err := io.ReadAll(mapped)
	require.NoError(t, err)
	require.Equal(t, "upper", string(data))
}

func TestMountIDMapRejectsNonUserNamespaceAndKeepsBothOwners(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	handle := test.Mount(t)
	wrong := test.Namespace(t, namespace.Mount)

	require.ErrorIs(t, handle.SetIDMap(wrong, mount.MountOnly), os.ErrInvalid)

	require.Equal(t, namespace.Mount, test.Value(t, wrong.Type))
	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)
}

func TestMountIDMapRejectsAlreadyAttachedMount(t *testing.T) {
	if !test.PrivilegedMountNamespace(t) {
		return
	}

	handle := test.Mount(t)
	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)
	user := test.MountIDMapNamespace(t, 60000, 60001)

	require.ErrorIs(t, handle.SetIDMap(user, mount.MountOnly), test.ErrInvalidArgument)
	require.Equal(t, namespace.User, test.Value(t, user.Type))
}
