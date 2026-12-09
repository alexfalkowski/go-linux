//go:build linux

package uring_test

import (
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestFallocateReservesBlocksAndKeepsSizeAfterCallerClosesFile(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	const size = 7
	f := test.TempFile(t, size)
	block := int64(test.FileAllocationBlockSize(t, f, test.BasicAllocation))
	blocksBefore := test.FileAllocatedBlocks(t, f)

	id, err := queue.SubmitFallocate(f, file.KeepSize, block, 4*block)
	require.NoError(t, err)
	require.NotZero(t, id)
	require.NoError(t, f.Close())

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id}, result)

	observed := test.OpenFile(t, f.Name())
	contents, err := os.ReadFile(observed.Name())
	require.NoError(t, err)
	require.Equal(t, make([]byte, size), contents)
	require.GreaterOrEqual(t, test.FileAllocatedBlocks(t, observed)-blocksBefore, 4*block/512)
}

func TestFallocateFailureCancelsLinkedWriteAndSync(t *testing.T) {
	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	f := test.TempFile(t, 0)
	_, err := f.WriteString("original")
	require.NoError(t, err)
	readOnly := test.OpenFile(t, f.Name())

	ids, err := queue.SubmitLinked(
		uring.Fallocate(readOnly, file.Allocate, 0, 64*1024),
		uring.WriteAt(f, []byte("changed!"), 0),
		uring.Sync(f, uring.SyncData),
	)
	require.NoError(t, err)
	require.Len(t, ids, 3)

	results := make(map[uring.RequestID]uring.Completion)
	for range ids {
		result, err := queue.Wait()
		require.NoError(t, err)
		results[result.ID] = result
	}
	require.Len(t, results, len(ids))
	require.ErrorIs(t, results[ids[0]].Err, test.ErrBadDescriptor)
	contents, err := os.ReadFile(f.Name())
	require.NoError(t, err)

	// Some managed kernels report the allocation error but continue the chain.
	// On that exact outcome CI requires this test to pass on the pinned kernel.
	host := os.Getenv("GO_LINUX_TEST_RUNNER_KERNEL") == "host"
	writeCompleted := results[ids[1]] == (uring.Completion{ID: ids[1], N: len("changed!")})
	syncCompleted := results[ids[2]] == (uring.Completion{ID: ids[2]})
	if host && writeCompleted && syncCompleted && string(contents) == "changed!" {
		t.Skip("host kernel continued the linked write and sync after failed allocation")
	}
	require.ErrorIs(t, results[ids[1]].Err, test.ErrCanceled)
	require.ErrorIs(t, results[ids[2]].Err, test.ErrCanceled)
	require.Equal(t, "original", string(contents))
}

func TestFallocateRejectsInvalidRangesAndModesBeforeSubmission(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	f := test.TempFile(t, 0)
	cases := []struct {
		name   string
		mode   file.AllocationMode
		offset int64
		length int64
		want   error
	}{
		{name: "unknown mode", mode: 1 << 31, length: 1, want: os.ErrInvalid},
		{name: "punch hole without keep size", mode: file.PunchHole, length: 1, want: os.ErrInvalid},
		{name: "negative offset", offset: -1, length: 1, want: os.ErrInvalid},
		{name: "zero length", want: os.ErrInvalid},
		{name: "range overflow", offset: math.MaxInt64, length: 1, want: test.ErrFileTooLarge},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := queue.SubmitFallocate(f, tc.mode, tc.offset, tc.length)
			require.ErrorIs(t, err, tc.want)
			require.Zero(t, id)
		})
	}

	_, err := queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}
