//go:build linux

package uring_test

import (
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestBatchReadsCompleteIndependently(t *testing.T) {
	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("abcdef")
	require.NoError(t, err)
	short, full, eof := []byte("???"), []byte("???"), []byte("?")

	ids, err := queue.SubmitBatch(
		uring.ReadAt(file, short, 4),
		uring.ReadvAt(file, [][]byte{full[:1], full[1:]}, 1),
		uring.ReadAt(file, eof, 6),
	)
	require.NoError(t, err)
	require.Len(t, ids, 3)
	results := make([]uring.Completion, 0, len(ids))
	for range ids {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		results = append(results, result)
	}

	require.ElementsMatch(t, []uring.Completion{
		{ID: ids[0], N: 2}, {ID: ids[1], N: 3}, {ID: ids[2], N: 0},
	}, results)
	require.Equal(t, "ef?", string(short))
	require.Equal(t, "bcd", string(full))
	require.Equal(t, "?", string(eof))
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestBatchRequiresSpaceForAllUnreadCompletions(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	write := uring.WriteAt(file, []byte("a"), 0)
	read := uring.ReadAt(file, make([]byte, 1), 0)
	previous, err := queue.SubmitBatch(write)
	require.NoError(t, err)
	require.Len(t, previous, 1)

	ids, err := queue.SubmitBatch(read, uring.ReadAt(file, make([]byte, 1), 1))
	require.ErrorIs(t, err, uring.ErrQueueFull)
	require.Nil(t, ids)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: previous[0], N: 1}, result)

	ids, err = queue.SubmitBatch(read)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	result, err = queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: 1}, result)
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestBatchRejectsInvalidOperationsBeforePublishing(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	write := uring.WriteAt(file, []byte("staged"), 0)
	before := test.Descriptors(t)

	ids, err := queue.SubmitBatch()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	ids, err = queue.SubmitBatch(write, uring.Operation{})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	require.Equal(t, before, test.Descriptors(t))
	ids, err = queue.SubmitBatch(write, uring.LinkTimeout(time.Millisecond, uring.Monotonic))
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	require.Equal(t, before, test.Descriptors(t))

	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Empty(t, content)
	ids, err = queue.SubmitBatch(write)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: 6}, result)
}

func TestRefusedBatchLeavesQueueReusable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	before := test.Descriptors(t)
	refuse := func() {
		test.RefuseIOUringEnter(t)
		ids, err := queue.SubmitBatch(
			uring.WriteAt(file, []byte("refused"), 0),
			uring.WriteAt(file, []byte("also refused"), 8),
		)
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Nil(t, ids)
	}
	test.LockedThread(t, refuse)

	require.Equal(t, before, test.Descriptors(t))
	_, err := queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
	ids, err := queue.SubmitBatch(uring.WriteAt(file, []byte("retry"), 0))
	require.NoError(t, err)
	require.Len(t, ids, 1)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: 5}, result)
	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "retry", string(content))
}
