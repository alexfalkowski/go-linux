//go:build linux

package mount_test

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestCloneSharesExtentsAndKeepsWritesPrivate(t *testing.T) {
	path := test.XFSFilesystem(t)
	if path == "" {
		return
	}

	source, err := os.CreateTemp(path, "source-")
	require.NoError(t, err)
	test.Cleanup(t, source)
	destination, err := os.CreateTemp(path, "clone-")
	require.NoError(t, err)
	test.Cleanup(t, destination)
	block := test.FileAllocationBlockSize(t, source, test.BasicAllocation)
	secondBlock := uint64(block) //nolint:gosec // statfs gives the positive block size of the fixture filesystem.
	original := append(bytes.Repeat([]byte("a"), block), bytes.Repeat([]byte("b"), block)...)
	_, err = source.Write(original)
	require.NoError(t, err)
	require.NoError(t, source.Sync())
	const destinationOffset = 7
	_, err = destination.Seek(destinationOffset, io.SeekStart)
	require.NoError(t, err)

	require.NoError(t, file.Clone(source, destination))

	offset, err := source.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, len(original), offset)
	offset, err = destination.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, destinationOffset, offset)
	info, err := destination.Stat()
	require.NoError(t, err)
	require.EqualValues(t, len(original), info.Size())
	require.Equal(t, original, test.ReadAt(t, destination, 0, len(original)))
	requireSharedCloneExtents(t, source, destination, 0, secondBlock)

	test.WriteAt(t, destination, 0, "z")
	require.NoError(t, destination.Sync())

	modified := bytes.Clone(original)
	modified[0] = 'z'
	require.Equal(t, modified, test.ReadAt(t, destination, 0, len(modified)))
	require.Equal(t, original, test.ReadAt(t, source, 0, len(original)))

	t.Run("preserve data beyond the source EOF", func(t *testing.T) {
		longer, err := os.CreateTemp(path, "longer-")
		require.NoError(t, err)
		test.Cleanup(t, longer)
		const tail = "existing tail"
		tailOffset := int64(len(original))
		test.WriteAt(t, longer, tailOffset, tail)

		require.NoError(t, file.Clone(source, longer))

		require.Equal(t, original, test.ReadAt(t, longer, 0, len(original)))
		require.Equal(t, []byte(tail), test.ReadAt(t, longer, tailOffset, len(tail)))
	})
}

func TestFallocateUnsharesOnlyTheSelectedReflinkedRange(t *testing.T) {
	path := test.XFSFilesystem(t)
	if path == "" {
		return
	}

	for _, scenario := range []struct {
		name        string
		mode        file.AllocationMode
		extraBlocks int
	}{
		{name: "extend past EOF", mode: file.UnshareRange, extraBlocks: 1},
		{name: "preserve EOF", mode: file.UnshareRange | file.KeepSize},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			source, err := os.CreateTemp(path, "source-")
			require.NoError(t, err)
			test.Cleanup(t, source)
			clone, err := os.CreateTemp(path, "clone-")
			require.NoError(t, err)
			test.Cleanup(t, clone)
			block := test.FileAllocationBlockSize(t, source, test.BasicAllocation)
			selectedOffset := uint64(block) //nolint:gosec // statfs gives the positive block size of the fixture filesystem.
			originalEOF := 2 * selectedOffset
			original := append(bytes.Repeat([]byte("a"), block), bytes.Repeat([]byte("b"), block)...)
			_, err = source.Write(original)
			require.NoError(t, err)
			require.NoError(t, source.Sync())
			test.CloneFile(t, clone, source)

			neighbor := test.FileExtentAt(t, source, 0)
			selected := test.FileExtentAt(t, source, selectedOffset)
			require.True(t, neighbor.Shared)
			require.True(t, selected.Shared)
			require.Equal(t, neighbor, test.FileExtentAt(t, clone, 0))
			require.Equal(t, selected, test.FileExtentAt(t, clone, selectedOffset))
			require.False(t, test.FileBlockAllocatedAt(t, clone, originalEOF), "the range beyond the original EOF must start unmapped")
			_, err = clone.Seek(11, io.SeekStart)
			require.NoError(t, err)

			require.NoError(t, file.Fallocate(clone, scenario.mode, int64(block), int64(2*block)))

			require.True(t, test.FileBlockAllocatedAt(t, clone, originalEOF), "the block past the original EOF must be allocated")
			private := test.FileExtentAt(t, clone, selectedOffset)
			require.False(t, private.Shared, "the selected block must be private")
			require.NotEqual(t, selected.Physical, private.Physical)
			require.Equal(t, neighbor, test.FileExtentAt(t, clone, 0), "the preceding block must stay shared")
			require.Equal(t, neighbor, test.FileExtentAt(t, source, 0))
			offset, err := clone.Seek(0, io.SeekCurrent)
			require.NoError(t, err)
			require.EqualValues(t, 11, offset)

			growth := make([]byte, scenario.extraBlocks*block)
			info, err := clone.Stat()
			require.NoError(t, err)
			require.EqualValues(t, len(original)+len(growth), info.Size(), "logical EOF")
			contents, err := os.ReadFile(clone.Name())
			require.NoError(t, err)
			require.Equal(t, append(bytes.Clone(original), growth...), contents)
			contents, err = os.ReadFile(source.Name())
			require.NoError(t, err)
			require.Equal(t, original, contents)
		})
	}
}

func requireSharedCloneExtents(t *testing.T, source, destination *os.File, offsets ...uint64) {
	t.Helper()

	for _, offset := range offsets {
		extent := test.FileExtentAt(t, source, offset)
		require.True(t, extent.Shared, "expected sharing at file offset %d", offset)
		require.Equal(t, extent, test.FileExtentAt(t, destination, offset))

		page, err := file.ReadExtents(destination, offset, 1, 1)
		require.NoError(t, err)
		require.Len(t, page.Extents, 1)
		require.NotZero(t, page.Extents[0].Flags&file.ExtentShared, "expected FIEMAP sharing at file offset %d", offset)
	}
}
