//go:build linux

package mount_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mount"
	"github.com/alexfalkowski/go-linux/v7/xattr"
	"github.com/stretchr/testify/require"
)

func TestPickRejectsInvalidArgumentsWithoutAcquiringAContext(t *testing.T) {
	before := test.DescriptorCount(t)

	config, err := mount.Pick(nil, "", 0)
	test.NoResource(t, config, err, os.ErrInvalid)

	config, err = mount.Pick(nil, "/", mount.PickNoFollow|1<<31)
	test.NoResource(t, config, err, os.ErrInvalid)
	require.Equal(t, before, test.DescriptorCount(t))
}

func TestPickRejectsClosedLookupFilesWithoutAcquiringAContext(t *testing.T) {
	dir := test.OpenFile(t, t.TempDir())
	require.NoError(t, dir.Close())
	before := test.DescriptorCount(t)

	config, err := mount.Pick(dir, ".", 0)
	test.NoResource(t, config, err, os.ErrClosed)
	require.Equal(t, before, test.DescriptorCount(t))
}

func TestPickFollowsFinalSymlinksByDefault(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	require.NoError(t, os.Mkdir(target, 0o700))
	test.AttachMount(t, test.Mount(t), nil, target, target)
	require.NoError(t, os.Symlink("target", filepath.Join(dir, "link")))
	anchor := test.OpenFile(t, dir)
	before := test.DescriptorCount(t)

	config, err := mount.Pick(anchor, "link", mount.PickNoFollow)
	test.NoResource(t, config, err, test.ErrInvalidArgument)
	require.Equal(t, before, test.DescriptorCount(t))

	config, err = mount.Pick(anchor, "link", 0)
	require.NoError(t, err)
	test.Cleanup(t, config)
}

func TestPickedContextCanReconfigureRepeatedlyAfterClosingLookupFile(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	path := t.TempDir()
	test.AttachMount(t, test.Mount(t), nil, path, path)
	root := test.OpenFile(t, path)
	before := test.Descriptors(t)

	config, err := mount.Pick(root, "", 0)
	require.NoError(t, err)
	test.Cleanup(t, config)
	test.CloseOnExec(t, test.NewDescriptor(t, before))
	observer := test.OpenFile(t, path)
	require.NoError(t, root.Close())

	require.NoError(t, config.SetString("size", "2m"))
	require.NoError(t, config.Reconfigure())
	initial, err := file.StatFS(observer)
	require.NoError(t, err)
	require.Positive(t, initial.FragmentSize)
	initialCapacity := initial.Blocks * uint64(initial.FragmentSize) //nolint:gosec // The fragment size is positive.
	require.Equal(t, uint64(2<<20), initialCapacity)
	require.Equal(t, initialCapacity, test.FilesystemCapacity(t, path))

	require.NoError(t, config.SetString("size", "4m"))
	require.NoError(t, config.Reconfigure())
	resized, err := file.StatFS(observer)
	require.NoError(t, err)
	require.Equal(t, initial.FragmentSize, resized.FragmentSize)
	resizedCapacity := resized.Blocks * uint64(initial.FragmentSize) //nolint:gosec // The fragment size is positive.
	require.Equal(t, uint64(4<<20), resizedCapacity)
	require.Equal(t, resizedCapacity, test.FilesystemCapacity(t, path))
}

func TestMountLeavesItsConfigAvailableForReconfiguration(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	require.NoError(t, config.Create())
	handle, err := config.Mount(0)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)

	require.NoError(t, config.SetString("size", "2m"))
	require.NoError(t, config.Reconfigure())
	require.Equal(t, uint64(2<<20), test.FilesystemCapacity(t, path))
}

func TestReconfigurationFailureDrainsDiagnosticsAndLeavesTheConfigOwned(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	path := t.TempDir()
	test.AttachMount(t, test.Mount(t), nil, path, path)
	payload := make([]byte, 2*os.Getpagesize())
	require.NoError(t, os.WriteFile(filepath.Join(path, "contents"), payload, 0o600))
	before := test.DescriptorCount(t)
	config, err := mount.Pick(nil, path, 0)
	require.NoError(t, err)
	test.Cleanup(t, config)
	require.NoError(t, config.SetString("nr_blocks", "1"))

	err = config.Reconfigure()
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	var failure *mount.Error
	require.ErrorAs(t, err, &failure)
	require.Contains(t, failure.Error(), "Too small a size for current use")
	require.NoError(t, failure.DiagnosticError)
	require.Nil(t, test.Value(t, config.Diagnostics))

	require.ErrorIs(t, config.SetString("size", "2m"), test.ErrBusy)
	require.NoError(t, config.Close())
	require.Equal(t, before, test.DescriptorCount(t))
	require.ErrorIs(t, config.Reconfigure(), os.ErrClosed)
}

func TestReconfigureRejectsAContextThatHasNotMounted(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)

	require.ErrorIs(t, config.Reconfigure(), test.ErrBusy)
	require.NoError(t, config.Create())
	require.ErrorIs(t, config.Reconfigure(), test.ErrBusy)
}

func TestBinaryParameterRejectsSizesOutsideTheKernelLimit(t *testing.T) {
	var config mount.Config

	require.ErrorIs(t, config.SetBinary("size", nil), test.ErrInvalidArgument)
	require.ErrorIs(t, config.SetBinary("size", make([]byte, (1<<20)+1)), test.ErrInvalidArgument)
}

func TestInvalidPathAndFileParametersFailBeforeContextAccess(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	require.NoError(t, config.Close())

	require.ErrorIs(t, config.SetPath("source", nil, ""), os.ErrInvalid)
	require.ErrorIs(t, config.SetFile("source", nil), os.ErrInvalid)
}

func TestBinaryParameterReachesTheFilesystemParser(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	value := make([]byte, 1<<20)
	copy(value, "1m\x00")

	err := config.SetBinary("size", value)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	var failure *mount.Error
	require.ErrorAs(t, err, &failure)
	require.Contains(t, failure.Error(), "Bad value for 'size'")

	require.NoError(t, config.SetString("size", "1m"))
	require.NoError(t, config.Create())
}

func TestPathParameterResolvesRelativeToTheBorrowedDirectory(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	device := test.BlockDevice(t)
	config := test.MountFilesystemConfig(t, "ext4")
	path := filepath.Join(t.TempDir(), "lookup")
	require.NoError(t, os.Mkdir(path, 0o700))
	require.NoError(t, os.Symlink(device, filepath.Join(path, "journal")))
	dir := test.OpenFile(t, path)
	require.NoError(t, os.Rename(path, path+"-moved"))

	// ext4 resolves the journal inode during the setter. No mount or device I/O occurs.
	err := config.SetPath("journal_path", dir, "missing")
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	var failure *mount.Error
	require.ErrorAs(t, err, &failure)
	require.Contains(t, failure.Error(), "Lookup failure for 'missing'")

	err = config.SetPath("journal_path", dir, "journal")
	require.NoError(t, err)

	_, err = dir.Stat()
	require.NoError(t, err)
}

func TestEmptyPathParameterSelectsAnOpenBlockInode(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	device := test.BlockDevice(t)
	config := test.MountFilesystemConfig(t, "ext4")
	dir := test.OpenFile(t, filepath.Dir(device))
	journal, err := file.OpenAt(dir, filepath.Base(device), file.OpenOptions{Flags: file.Path})
	require.NoError(t, err)
	test.Cleanup(t, journal)

	err = config.SetPath("journal_path", dir, "")
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	var failure *mount.Error
	require.ErrorAs(t, err, &failure)
	require.Contains(t, failure.Error(), "Non-blockdev")

	err = config.SetPath("journal_path", journal, "")
	require.NoError(t, err)

	require.NoError(t, journal.Close())
}

func TestFileParameterKeepsOverlayLayersAfterClosingTheBorrowedFiles(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountFilesystemConfig(t, "overlay")
	layers := t.TempDir()
	test.AttachMount(t, test.Mount(t), nil, layers, layers)

	for _, name := range []string{"first", "second"} {
		path := filepath.Join(layers, name)
		require.NoError(t, os.Mkdir(path, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(path, name), []byte(name), 0o600))
		layer := test.OpenFile(t, path)
		require.NoError(t, os.Rename(path, path+"-moved"))

		require.NoError(t, config.SetFile("lowerdir+", layer))
		require.NoError(t, layer.Close())
	}

	require.NoError(t, config.Create())
	handle, err := config.Mount(0)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	target := t.TempDir()
	test.AttachMount(t, handle, nil, target, target)

	for _, name := range []string{"first", "second"} {
		data, err := os.ReadFile(filepath.Join(target, name))
		require.NoError(t, err)
		require.Equal(t, name, string(data))
	}
}

func TestOverlayDeviceWhiteoutHidesOnlyTheSelectedName(t *testing.T) {
	if !test.PrivilegedMountNamespace(t) {
		return
	}

	base, higher := overlayWhiteoutLayers(t)
	test.CreateWhiteoutDevice(t, filepath.Join(higher, "deleted"))

	requireOverlayWhiteout(t, base, higher)
}

func TestOverlayXattrWhiteoutHidesOnlyTheSelectedName(t *testing.T) {
	if !test.PrivilegedMountNamespace(t) {
		return
	}

	base, higher := overlayWhiteoutLayers(t)
	marker := filepath.Join(higher, "deleted")
	require.NoError(t, os.WriteFile(marker, nil, 0o600))
	require.NoError(t, xattr.Set(test.OpenFile(t, marker), "trusted.overlay.whiteout", nil, xattr.Create))
	// The parent marker makes directory iteration recognize file whiteouts.
	require.NoError(t, xattr.Set(test.OpenFile(t, higher), "trusted.overlay.opaque", []byte("x"), xattr.Create))

	requireOverlayWhiteout(t, base, higher)
}

func overlayWhiteoutLayers(t *testing.T) (string, string) {
	t.Helper()
	layers := t.TempDir()
	test.AttachMount(t, test.Mount(t), nil, layers, layers)
	base, higher := filepath.Join(layers, "base"), filepath.Join(layers, "higher")
	require.NoError(t, os.Mkdir(base, 0o700))
	require.NoError(t, os.Mkdir(higher, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(base, "deleted"), []byte("base contents"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(base, "sibling"), []byte("sibling contents"), 0o600))
	return base, higher
}

func requireOverlayWhiteout(t *testing.T, base, higher string) {
	t.Helper()
	config := test.MountFilesystemConfig(t, "overlay")
	for _, path := range []string{higher, base} {
		layer := test.OpenFile(t, path)
		require.NoError(t, config.SetFile("lowerdir+", layer))
		require.NoError(t, layer.Close())
	}
	require.NoError(t, config.Create())
	handle, err := config.Mount(0)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	merged := t.TempDir()
	test.AttachMount(t, handle, nil, merged, merged)

	_, err = os.Lstat(filepath.Join(merged, "deleted"))
	require.ErrorIs(t, err, os.ErrNotExist)
	entries, err := os.ReadDir(merged)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "sibling", entries[0].Name())
	sibling, err := os.ReadFile(filepath.Join(merged, "sibling"))
	require.NoError(t, err)
	require.Equal(t, "sibling contents", string(sibling))
	contents, err := os.ReadFile(filepath.Join(base, "deleted"))
	require.NoError(t, err)
	require.Equal(t, "base contents", string(contents))
}

func TestRejectedFileParameterLeavesTheBorrowedFileAndContextUsable(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	file := test.OpenFile(t, t.TempDir())
	before := test.DescriptorCount(t)

	err := config.SetFile("size", file)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	var failure *mount.Error
	require.ErrorAs(t, err, &failure)
	require.NotEmpty(t, failure.Diagnostics)
	require.Equal(t, before, test.DescriptorCount(t))

	require.NoError(t, file.Close())
	require.NoError(t, config.SetString("size", "1m"))
	require.NoError(t, config.Create())
}

func TestClosedParameterFilesAreRejected(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	file := test.OpenFile(t, t.TempDir())
	require.NoError(t, file.Close())

	require.ErrorIs(t, config.SetFile("size", file), os.ErrClosed)
	require.ErrorIs(t, config.SetPath("size", file, "."), os.ErrClosed)
}
