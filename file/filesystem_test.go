//go:build linux

package file_test

import (
	"io"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestStatFSReadsCapacityFromAPathHandle(t *testing.T) {
	path := t.TempDir()
	dir := test.OpenFile(t, path)
	handle, err := file.Open(dir, ".", file.OpenOptions{Flags: file.Path})
	require.NoError(t, err)
	test.Cleanup(t, handle)

	stats, err := file.StatFS(handle)
	require.NoError(t, err)
	native := test.FilesystemStat(t, path)
	require.Equal(t, native.Blocks, stats.Blocks)
	require.Equal(t, native.Bsize, stats.BlockSize)
	require.Equal(t, native.Frsize, stats.FragmentSize)

	info, err := handle.Stat()
	require.NoError(t, err)
	require.True(t, info.IsDir())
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
