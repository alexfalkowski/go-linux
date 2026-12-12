//go:build linux

package file_test

import (
	"io"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestFdatasyncPreservesTheBorrowedFileOffset(t *testing.T) {
	f := test.TempFile(t, 0)
	_, err := f.WriteString("log record")
	require.NoError(t, err)

	require.NoError(t, file.Fdatasync(f))

	offset, err := f.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, len("log record"), offset)
}

func TestFdatasyncPreservesThePipeError(t *testing.T) {
	_, writer := test.Pipe(t)

	err := file.Fdatasync(writer)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "fdatasync", pathError.Op)
	require.Equal(t, writer.Name(), pathError.Path)

	_, err = writer.WriteString("x")
	require.NoError(t, err)
}

func TestFdatasyncRejectsUnavailableFiles(t *testing.T) {
	require.ErrorIs(t, file.Fdatasync(nil), os.ErrInvalid)
	require.ErrorIs(t, file.Fdatasync(new(os.File)), os.ErrInvalid)

	f := test.TempFile(t, 0)
	require.NoError(t, f.Close())

	require.ErrorIs(t, file.Fdatasync(f), os.ErrClosed)
}

func TestFdatasyncCanRaceWithClose(t *testing.T) {
	for range 16 {
		f := test.TempFile(t, 0)
		result := make(chan error, 1)
		go func() {
			result <- file.Fdatasync(f)
		}()

		require.NoError(t, f.Close())
		if err := test.Receive(t, result); err != nil {
			require.ErrorIs(t, err, os.ErrClosed)
		}
	}
}

func TestSyncRangePreservesTheBorrowedFileOffset(t *testing.T) {
	f := test.TempFile(t, 0)
	const header = "header\n"
	const record = "record\n"
	_, err := f.WriteString(header + record)
	require.NoError(t, err)
	recordOffset := int64(len(header))

	require.NoError(t, file.SyncRange(f, file.WaitBefore|file.Writeback, recordOffset, int64(len(record))))
	require.NoError(t, file.SyncRange(f, file.WaitAfter, recordOffset, 0))
	require.NoError(t, file.SyncRange(f, 0, 0, 0))

	offset, err := f.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, len(header)+len(record), offset)
}

func TestSyncRangeValidatesInputsBeforeBorrowing(t *testing.T) {
	f := test.TempFile(t, 0)
	require.NoError(t, f.Close())

	unknownFlags := file.Writeback | file.SyncRangeFlags(1<<3)
	require.ErrorIs(t, file.SyncRange(f, unknownFlags, 0, 1), os.ErrInvalid, "unknown flag")
	require.ErrorIs(t, file.SyncRange(f, file.Writeback, -1, 1), os.ErrInvalid, "negative offset")
	require.ErrorIs(t, file.SyncRange(f, file.Writeback, 0, -1), os.ErrInvalid, "negative length")
	require.ErrorIs(t, file.SyncRange(f, file.Writeback, math.MaxInt64, 1), os.ErrInvalid, "overflow")
	require.ErrorIs(t, file.SyncRange(f, file.Writeback, math.MaxInt64-1, 1), os.ErrClosed, "largest valid range end")
}

func TestSyncRangeRejectsNilAndZeroFiles(t *testing.T) {
	require.ErrorIs(t, file.SyncRange(nil, file.Writeback, 0, 1), os.ErrInvalid)
	require.ErrorIs(t, file.SyncRange(new(os.File), file.Writeback, 0, 1), os.ErrInvalid)
}

func TestSyncRangePreservesThePipeErrorWithZeroFlags(t *testing.T) {
	reader, writer := test.Pipe(t)

	err := file.SyncRange(reader, 0, 0, 0)
	require.ErrorIs(t, err, test.ErrIllegalSeek)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "sync_file_range", pathError.Op)
	require.Equal(t, reader.Name(), pathError.Path)

	_, err = writer.WriteString("x")
	require.NoError(t, err)
	var data [1]byte
	_, err = io.ReadFull(reader, data[:])
	require.NoError(t, err)
	require.Equal(t, byte('x'), data[0])
}

func TestSyncFSRejectsUnavailableFiles(t *testing.T) {
	require.ErrorIs(t, file.SyncFS(nil), os.ErrInvalid)
	require.ErrorIs(t, file.SyncFS(new(os.File)), os.ErrInvalid)

	f := test.TempFile(t, 0)
	require.NoError(t, f.Close())

	require.ErrorIs(t, file.SyncFS(f), os.ErrClosed)
}
