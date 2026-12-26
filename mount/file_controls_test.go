//go:build linux

package mount_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestStatFSDistinguishesReservedBlocksOnExt4(t *testing.T) {
	path := test.Ext4Filesystem(t, test.Ext4NoQuota)
	if path == "" {
		return
	}
	dir := test.OpenFile(t, path)

	stats, err := file.StatFS(dir)
	require.NoError(t, err)
	require.Greater(t, stats.FreeBlocks, stats.AvailableBlocks)

	native := test.FilesystemStat(t, path)
	require.Equal(t, file.FilesystemStats{
		Blocks:          native.Blocks,
		FreeBlocks:      native.Bfree,
		AvailableBlocks: native.Bavail,
		BlockSize:       native.Bsize,
		FragmentSize:    native.Frsize,
		Inodes:          native.Files,
		FreeInodes:      native.Ffree,
		Flags:           file.FilesystemFlags(native.Flags),
	}, stats)
}

func TestWriteAtomicAtOverwritesXFSRecordAtExplicitOffset(t *testing.T) {
	path := test.XFSFilesystem(t)
	if path == "" {
		return
	}

	dir := test.OpenFile(t, path)
	segment, err := file.OpenAt(dir, "segment", file.OpenOptions{
		Flags: file.Direct | file.DataSync | file.ReadWrite | file.Append | file.Create,
		Perm:  0o600,
	})
	require.NoError(t, err)
	test.Cleanup(t, segment)
	metadata, err := file.Stat(segment, file.MaskAtomicWrite|file.MaskDirectIOAlignment)
	require.NoError(t, err)
	require.NotZero(t, metadata.Mask&file.MaskAtomicWrite)
	require.NotZero(t, metadata.Mask&file.MaskDirectIOAlignment)
	require.Positive(t, metadata.DirectIOMemoryAlignment)
	require.Positive(t, metadata.DirectIOOffsetAlignment)
	size := 2 * metadata.AtomicWriteUnitMin
	require.LessOrEqual(t, size, metadata.AtomicWriteUnitMax)
	require.Zero(t, metadata.AtomicWriteUnitMin%metadata.DirectIOOffsetAlignment)

	segmentPath := filepath.Join(path, "segment")
	initial := bytes.Repeat([]byte{'a'}, int(2*size))
	require.NoError(t, os.WriteFile(segmentPath, initial, 0o600))
	require.NoError(t, file.Fdatasync(segment))
	_, err = segment.Seek(17, io.SeekStart)
	require.NoError(t, err)
	record := test.AlignedBuffer(t, size, metadata.DirectIOMemoryAlignment)
	copy(record, "updated journal record")

	written, err := file.WriteAtomicAt(segment, record, int64(metadata.AtomicWriteUnitMin))
	require.ErrorIs(t, err, test.ErrInvalidArgument, "direct-I/O alignment alone is insufficient for a protected write")
	require.Zero(t, written)
	contents, err := os.ReadFile(segmentPath)
	require.NoError(t, err)
	require.Equal(t, initial, contents)

	written, err = file.WriteAtomicAt(segment, record, int64(size))
	require.NoError(t, err)
	require.Equal(t, len(record), written)
	position, err := segment.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.Equal(t, int64(17), position)
	contents, err = os.ReadFile(segmentPath)
	require.NoError(t, err)
	copy(initial[size:], record)
	require.Equal(t, initial, contents, "the second record is replaced even on an append descriptor")
}

func TestDirectIOOnXFS(t *testing.T) {
	path := test.XFSFilesystem(t)
	if path == "" {
		return
	}

	dir := test.OpenFile(t, path)
	segment, err := file.OpenAt(dir, "segment", file.OpenOptions{
		Flags: file.Direct | file.ReadWrite | file.Create,
		Perm:  0o600,
	})
	require.NoError(t, err)
	test.Cleanup(t, segment)
	alignment := test.FileStatx(t, segment, test.ExtendedStatxMask)
	require.Greater(t, alignment.Dio_mem_align, uint32(1), "XFS buffer alignment")
	require.Greater(t, alignment.Dio_offset_align, uint32(1), "XFS offset and length alignment")
	size := alignment.Dio_offset_align

	t.Run("aligned round trip", func(t *testing.T) {
		record := test.AlignedBuffer(t, size, alignment.Dio_mem_align)
		copy(record, "record")
		readback := test.AlignedBuffer(t, size, alignment.Dio_mem_align)

		written, err := segment.WriteAt(record, 0)
		require.NoError(t, err)
		require.Equal(t, len(record), written)
		read, err := segment.ReadAt(readback, 0)
		require.NoError(t, err)

		require.Equal(t, len(record), read)
		require.Equal(t, record, readback)
	})

	t.Run("misaligned writes", func(t *testing.T) {
		record := test.AlignedBuffer(t, size+1, alignment.Dio_mem_align)
		for _, scenario := range []struct {
			name   string
			record []byte
			offset int64
		}{
			{name: "buffer", record: record[1:]},
			{name: "length", record: record[:size-1]},
			{name: "offset", record: record[:size], offset: 1},
		} {
			t.Run(scenario.name, func(t *testing.T) {
				written, err := segment.WriteAt(scenario.record, scenario.offset)
				require.ErrorIs(t, err, test.ErrInvalidArgument)
				require.Zero(t, written)
			})
		}
	})
}

func TestRenameCreatesXFSWhiteout(t *testing.T) {
	path := test.XFSFilesystem(t)
	if path == "" {
		return
	}

	for _, scenario := range []struct {
		name         string
		mode         file.RenameMode
		targetExists bool
	}{
		{name: "replace", mode: file.Whiteout, targetExists: true},
		{name: "no replace", mode: file.WhiteoutNoReplace},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := filepath.Join(path, scenario.name)
			require.NoError(t, os.Mkdir(root, 0o700))
			dir := test.OpenFile(t, root)
			oldPath, newPath := filepath.Join(root, "source"), filepath.Join(root, "target")
			require.NoError(t, os.WriteFile(oldPath, []byte("moved contents"), 0o600))
			source, err := os.Stat(oldPath)
			require.NoError(t, err)
			if scenario.targetExists {
				require.NoError(t, os.WriteFile(newPath, []byte("old target"), 0o600))
			}

			require.NoError(t, file.RenameAt(dir, "source", dir, "target", scenario.mode))

			moved, err := os.Stat(newPath)
			require.NoError(t, err)
			require.True(t, os.SameFile(source, moved), "the destination identifies the original inode")
			whiteout, err := os.Lstat(oldPath)
			require.NoError(t, err)
			require.Equal(t, os.ModeDevice|os.ModeCharDevice, whiteout.Mode().Type())
			major, minor := test.PathDeviceNumbers(t, oldPath)
			require.Zero(t, major, "whiteout device major")
			require.Zero(t, minor, "whiteout device minor")
		})
	}
}

func TestRenameXFSWhiteoutNoReplacePreservesExistingNames(t *testing.T) {
	path := test.XFSFilesystem(t)
	if path == "" {
		return
	}

	dir := test.OpenFile(t, path)
	oldPath, newPath := filepath.Join(path, "source"), filepath.Join(path, "target")
	require.NoError(t, os.WriteFile(oldPath, []byte("source contents"), 0o600))
	require.NoError(t, os.WriteFile(newPath, []byte("target contents"), 0o600))

	err := file.RenameAt(dir, "source", dir, "target", file.WhiteoutNoReplace)
	require.ErrorIs(t, err, test.ErrExists)

	source, err := os.ReadFile(oldPath)
	require.NoError(t, err)
	require.Equal(t, "source contents", string(source))
	target, err := os.ReadFile(newPath)
	require.NoError(t, err)
	require.Equal(t, "target contents", string(target))
}
