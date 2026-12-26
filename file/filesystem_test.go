//go:build linux

package file_test

import (
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/procfs"
	"github.com/stretchr/testify/require"
)

func TestStatFSReadsCapacityFromAPathHandle(t *testing.T) {
	path := t.TempDir()
	dir := test.OpenFile(t, path)
	handle, err := file.OpenAt(dir, ".", file.OpenOptions{Flags: file.Path})
	require.NoError(t, err)
	test.Cleanup(t, handle)

	stats, err := file.StatFS(handle)
	require.NoError(t, err)
	native := test.FilesystemStat(t, path)
	require.Equal(t, native.Blocks, stats.Blocks)
	require.Equal(t, native.Bsize, stats.BlockSize)
	require.Equal(t, native.Frsize, stats.FragmentSize)
	require.Equal(t, file.FilesystemFlags(native.Flags), stats.Flags)
	require.False(t, stats.IsReadOnly(), "the temporary directory is on a writable mount")

	info, err := handle.Stat()
	require.NoError(t, err)
	require.True(t, info.IsDir())
}

func TestStatFSReportsTheMountReadOnlyFlag(t *testing.T) {
	dir := test.OpenFile(t, "/sys")
	native := test.FilesystemStat(t, dir.Name())

	stats, err := file.StatFS(dir)
	require.NoError(t, err)
	require.Equal(t, native.Flags&test.StatReadOnly != 0, stats.IsReadOnly())
}

func TestFilesystemStatsRecognizeReadOnlyAmongOtherFlags(t *testing.T) {
	stats := file.FilesystemStats{Flags: 1 << 62}
	require.False(t, stats.IsReadOnly(), "an unknown flag alone does not mark the mount read-only")

	stats.Flags |= file.FilesystemReadOnly
	require.True(t, stats.IsReadOnly(), "other flags do not hide the read-only bit")
}

func TestStatFSPreservesTheOffsetOfAnUnlinkedFile(t *testing.T) {
	f := test.TempFile(t, 0)
	_, err := f.WriteString("segment")
	require.NoError(t, err)
	require.NoError(t, os.Remove(f.Name()))

	stats, err := file.StatFS(f)
	require.NoError(t, err)
	require.Positive(t, stats.Blocks)

	offset, err := f.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, len("segment"), offset)
}

func TestStatFSExampleReportsAvailableBytesAndFreeInodes(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	config := test.MountConfig(t)
	require.NoError(t, config.SetString("size", "1m"))
	require.NoError(t, config.SetString("nr_inodes", "16"))
	require.NoError(t, config.Create())
	handle, err := config.Mount(0)
	require.NoError(t, err)
	test.Cleanup(t, handle)

	path := t.TempDir()
	test.AttachMount(t, handle, nil, path, path)
	t.Chdir(path)
	require.Equal(t, "1048576 bytes available, 15 inodes free\n", test.ExampleOutput(t, ExampleStatFS))
}

func TestStatFSExampleReportsCapacityForTheSelectedMount(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}

	path := t.TempDir()
	config := test.MountConfig(t)
	require.NoError(t, config.SetString("size", "1m"))
	require.NoError(t, config.SetString("nr_inodes", "16"))
	require.NoError(t, config.Create())
	handle, err := config.Mount(0)
	require.NoError(t, err)
	test.Cleanup(t, handle)
	test.AttachMount(t, handle, nil, path, path)

	t.Chdir(path)
	pageSize := os.Getpagesize()
	require.NoError(t, os.WriteFile("occupied", make([]byte, pageSize), 0o600))
	want := fmt.Sprintf("1048576 bytes total, %d bytes available, 14 inodes free\n", 1024*1024-pageSize)
	require.Equal(t, want, test.ExampleOutput(t, ExampleStatFS_selectedMount))

	observed, err := selfMounts()
	require.NoError(t, err)
	var selected procfs.MountInfo
	for _, candidate := range observed {
		if candidate.MountPoint == path {
			selected = candidate
			break
		}
	}
	require.Positive(t, selected.ID, "the fixture mount must be enumerated")

	// The same path now opens a different mount while the recorded ID remains valid below it.
	test.AttachMount(t, test.Mount(t), nil, path, path)
	capacity, err := readMountCapacity(selected)
	require.ErrorIs(t, err, errMountIdentity)
	require.Zero(t, capacity, "a stale observation must not label the covering mount's capacity")
}

func TestStatFSRejectsUnavailableFiles(t *testing.T) {
	stats, err := file.StatFS(nil)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, stats)

	stats, err = file.StatFS(new(os.File))
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, stats)

	dir := test.OpenFile(t, t.TempDir())
	require.NoError(t, dir.Close())

	stats, err = file.StatFS(dir)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, stats)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "fstatfs", pathError.Op)
	require.Equal(t, dir.Name(), pathError.Path)
}
