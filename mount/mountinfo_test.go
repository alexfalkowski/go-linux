//go:build linux

package mount_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/mountinfo"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestStatmountRejectsInvalidRecordSizes(t *testing.T) {
	for _, size := range []uint32{0, 511, 513} {
		buffer := test.StatmountFixture(size, 0, 0, "")
		record, err := mountinfo.Decode(buffer)
		require.ErrorIs(t, err, test.ErrProtocol)
		require.Nil(t, record)
	}
}

func TestStatmountBoundsStringsToTheReportedRecord(t *testing.T) {
	for _, offset := range []uint32{1, 4, 1<<32 - 1} {
		buffer := test.StatmountFixture(516, offset, 0, "\x00abc\x00")
		record, err := mountinfo.Decode(buffer)
		require.NoError(t, err)

		value, err := record.String(test.StatmountOptionsOffset)
		require.ErrorIs(t, err, test.ErrProtocol)
		require.Empty(t, value)
	}
}

func TestStatmountRejectsTruncatedStringArrays(t *testing.T) {
	for _, count := range []uint32{3, 1 << 31} {
		buffer := test.StatmountFixture(517, 1, count, "\x00a\x00b\x00")
		record, err := mountinfo.Decode(buffer)
		require.NoError(t, err)

		values, err := record.Strings(test.StatmountOptionsOffset, test.StatmountOptionCountOffset)
		require.ErrorIs(t, err, test.ErrProtocol)
		require.Nil(t, values)
	}
}

func TestStatmountPreservesOptionBytesAndBoundaries(t *testing.T) {
	buffer := test.StatmountFixture(520, 1, 2, "\x00a,b\x00x\xff\x00")
	record, err := mountinfo.Decode(buffer)
	require.NoError(t, err)

	values, err := record.Strings(test.StatmountOptionsOffset, test.StatmountOptionCountOffset)

	require.NoError(t, err)
	require.Equal(t, []string{"a,b", "x\xff"}, values)
}
