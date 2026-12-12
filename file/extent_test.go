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

func TestReadExtentsPagesAcrossSparseRanges(t *testing.T) {
	const secondOffset = 1 << 20
	const end = 2 * secondOffset
	f := test.TempFile(t, end)
	test.WriteAt(t, f, 0, "first")
	test.WriteAt(t, f, secondOffset, "second")
	require.NoError(t, f.Sync())
	const position = 7
	_, err := f.Seek(position, io.SeekStart)
	require.NoError(t, err)

	first, err := file.ReadExtents(f, 0, end, 1)
	test.RequireExtentQuery(t, err)
	require.Len(t, first.Extents, 1)
	require.Zero(t, first.Extents[0].Offset)
	require.Positive(t, first.Extents[0].Length)
	require.Equal(t, first.Extents[0].Length, first.NextOffset, "resume at the first extent's exclusive end")
	require.Less(t, first.NextOffset, uint64(secondOffset), "the first extent must leave a hole before the second")

	second, err := file.ReadExtents(f, first.NextOffset, end-first.NextOffset, 1)
	require.NoError(t, err)
	require.Len(t, second.Extents, 1)
	require.EqualValues(t, secondOffset, second.Extents[0].Offset)
	require.NotZero(t, second.Extents[0].Flags&file.ExtentLast)
	require.Zero(t, second.NextOffset)

	both, err := file.ReadExtents(f, 0, end, 2)
	require.NoError(t, err)
	require.Equal(t, []file.Extent{first.Extents[0], second.Extents[0]}, both.Extents)
	require.Zero(t, both.NextOffset)

	inside, err := file.ReadExtents(f, secondOffset+1, 1, 1)
	require.NoError(t, err)
	require.Len(t, inside.Extents, 1)
	require.Equal(t, second.Extents[0].Offset, inside.Extents[0].Offset, "the mapping retains its original start")
	require.Equal(t, second.Extents[0].Length, inside.Extents[0].Length, "the mapping retains its original length")
	require.Zero(t, inside.NextOffset)

	hole, err := file.ReadExtents(f, first.NextOffset, secondOffset-first.NextOffset, 1)
	require.NoError(t, err)
	require.Zero(t, hole)

	positionAfter, err := f.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, position, positionAfter)
}

func TestReadExtentsReportsUnwrittenAllocation(t *testing.T) {
	f := test.TempFile(t, 0)
	block := test.FileAllocationBlockSize(t, f, test.BasicAllocation)
	require.Positive(t, block)
	require.NoError(t, file.Fallocate(f, file.Allocate, 0, int64(block)))

	page, err := file.ReadExtents(f, 0, 1, 1)
	test.RequireExtentQuery(t, err)
	require.Len(t, page.Extents, 1)
	require.NotZero(t, page.Extents[0].Flags&file.ExtentUnwritten)
	require.True(t, test.FileBlockUnwrittenAt(t, f, 0), "the filesystem must report unwritten storage")
}

func TestReadExtentsPreservesKernelError(t *testing.T) {
	reader, _ := test.Pipe(t)

	page, err := file.ReadExtents(reader, 0, 1, 1)
	require.ErrorIs(t, err, test.ErrNotSupported)
	require.Zero(t, page)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "fiemap", pathError.Op)
	require.Equal(t, reader.Name(), pathError.Path)
}

func TestReadExtentsRejectsInvalidRequests(t *testing.T) {
	f := test.TempFile(t, 0)
	require.NoError(t, f.Close())

	page, err := file.ReadExtents(f, 0, 1, 1)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, page)

	page, err = file.ReadExtents(f, 0, 0, 1)
	require.ErrorIs(t, err, os.ErrInvalid, "zero length must fail before descriptor access")
	require.Zero(t, page)

	page, err = file.ReadExtents(f, math.MaxUint64, 1, 1)
	require.ErrorIs(t, err, os.ErrInvalid, "wrapping ranges must fail before descriptor access")
	require.Zero(t, page)

	page, err = file.ReadExtents(f, 0, 1, 0)
	require.ErrorIs(t, err, os.ErrInvalid, "zero limit must fail before descriptor access")
	require.Zero(t, page)

	page, err = file.ReadExtents(f, 0, 1, 1025)
	require.ErrorIs(t, err, os.ErrInvalid, "a limit above the page bound must fail before descriptor access")
	require.Zero(t, page)

	page, err = file.ReadExtents(nil, 0, 1, 1)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, page)

	page, err = file.ReadExtents(new(os.File), 0, 1, 1)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, page)
}

func TestReadExtentsExampleReportsTheFirstMapping(t *testing.T) {
	f := test.TempFile(t, 0)
	_, err := file.ReadExtents(f, 0, 1, 1)
	test.RequireExtentQuery(t, err)

	test.RequireExampleOutput(t, ExampleReadExtents, "First extent starts at byte 1048576")
}
