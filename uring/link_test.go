//go:build linux

package uring_test

import (
	"os"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestLinkedOperationsRunInOrder(t *testing.T) {
	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	buffer := make([]byte, 6)

	ids, err := queue.SubmitLinked(
		uring.WritevAt(file, [][]byte{[]byte("rec"), []byte("ord")}, 0),
		uring.Sync(file, uring.SyncData),
		uring.ReadAt(file, buffer, 0),
	)
	require.NoError(t, err)
	require.Len(t, ids, 3)

	for index, count := range []int{6, 0, 6} {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		require.Equal(t, uring.Completion{ID: ids[index], N: count}, result)
	}
	require.Equal(t, "record", string(buffer))
}

func TestLinkFailureCancelsFollowingWrite(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	readonly, err := os.Open(file.Name())
	require.NoError(t, err)
	test.Cleanup(t, readonly)

	ids, err := queue.SubmitLinked(
		uring.WriteAt(readonly, []byte("fail"), 0),
		uring.WriteAt(file, []byte("canceled"), 0),
	)
	require.NoError(t, err)
	require.Len(t, ids, 2)

	failed, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, ids[0], failed.ID)
	require.ErrorIs(t, failed.Err, test.ErrBadDescriptor)

	canceled, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, ids[1], canceled.ID)
	require.ErrorIs(t, canceled.Err, test.ErrCanceled)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Empty(t, content)
}

func TestLinkedShortReadKeepsCountAndCancelsFollowingWrite(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("ab")
	require.NoError(t, err)
	buffer := []byte("???")

	ids, err := queue.SubmitLinked(
		uring.ReadvAt(file, [][]byte{buffer[:1], buffer[1:]}, 0),
		uring.WriteAt(file, []byte("canceled"), 0),
	)
	require.NoError(t, err)
	require.Len(t, ids, 2)

	short, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: 2}, short)
	require.Equal(t, "ab?", string(buffer))

	canceled, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, ids[1], canceled.ID)
	require.ErrorIs(t, canceled.Err, test.ErrCanceled)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "ab", string(content))
}

func TestLinkedTransferLimitAppliesOnlyBeforeASuccessor(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	// Reuse one allocation to request one byte beyond Linux's MAX_RW_COUNT.
	block := make([]byte, 2<<20)
	buffers := make([][]byte, 1024)
	for index := range buffers {
		buffers[index] = block
	}
	buffers[len(buffers)-1] = block[:len(block)-os.Getpagesize()+1]
	read := uring.ReadvAt(file, buffers, 0)
	syncFile := uring.Sync(file, uring.SyncData)

	ids, err := queue.SubmitLinked(read, syncFile)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)

	ids, err = queue.SubmitLinked(syncFile, read)
	require.NoError(t, err)
	require.Len(t, ids, 2)
	for _, id := range ids {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		require.Equal(t, uring.Completion{ID: id}, result)
	}
}

func TestLinkedSubmissionRequiresSpaceForEveryCompletion(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	previous, err := queue.SubmitReadAt(file, make([]byte, 1), 0)
	require.NoError(t, err)

	ids, err := queue.SubmitLinked(uring.WriteAt(file, []byte("x"), 0), uring.Sync(file, uring.SyncAll))
	require.ErrorIs(t, err, uring.ErrQueueFull)
	require.Nil(t, ids)

	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: previous, N: 1}, result)
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestLinkedStagingFailureDiscardsPreparedRequests(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	closedFile := test.TempFile(t, 0)
	require.NoError(t, closedFile.Close())
	before := test.Descriptors(t)

	ids, err := queue.SubmitLinked(uring.WriteAt(file, []byte("staged"), 0), uring.Sync(closedFile, uring.SyncData))
	require.ErrorIs(t, err, os.ErrClosed)
	require.Nil(t, ids)
	require.Equal(t, before, test.Descriptors(t))

	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Empty(t, content)
}

func TestRefusedLinkedSubmissionLeavesQueueReusable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	before := test.Descriptors(t)

	test.LockedThread(t, func() {
		test.RefuseIOUringEnter(t)
		ids, err := queue.SubmitLinked(uring.WriteAt(file, []byte("refused"), 0), uring.Sync(file, uring.SyncData))
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Nil(t, ids)
	})

	require.Equal(t, before, test.Descriptors(t))
	_, err := queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)

	id, err := queue.SubmitWriteAt(file, []byte("retry"), 0)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 5}, result)
}

func TestLinkedWriteRetainsItsBufferAndFileThroughCompletion(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	path := file.Name()
	const contents = "linked journal entry\n"
	buffer := []byte(contents)
	bufferRef := weak.Make(&buffer[0])

	ids, err := queue.SubmitLinked(uring.WriteAt(file, buffer, 0), uring.Sync(file, uring.SyncData))
	require.NoError(t, err)
	require.Len(t, ids, 2)
	require.NoError(t, file.Close())
	runtime.GC()
	require.NotNil(t, bufferRef.Value())

	written, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: len(contents)}, written)
	require.NoError(t, queue.Close())

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, contents, string(content))
}

func TestLinkedFixedRequestsKeepTablesBusyThroughCompletion(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	page := []byte("page")
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{page}))

	ids, err := queue.SubmitLinked(uring.WriteFixedAt(0, 0, len(page), 0), uring.Sync(file, uring.SyncData))
	require.NoError(t, err)
	require.Len(t, ids, 2)
	require.ErrorIs(t, queue.UnregisterBuffers(), test.ErrBusy)

	written, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: len(page)}, written)
	require.NoError(t, queue.UnregisterBuffers())
}
