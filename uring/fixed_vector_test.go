//go:build linux

package uring_test

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestFixedVectorsTransferSlicesInOrder(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedVectorIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("012345")
	require.NoError(t, err)
	appendFile, err := os.OpenFile(file.Name(), os.O_RDWR|os.O_APPEND, 0)
	require.NoError(t, err)
	test.Cleanup(t, appendFile)
	buffer := []byte("cd--ab??????")
	require.NoError(t, queue.RegisterFiles([]*os.File{nil, appendFile}))
	require.NoError(t, queue.RegisterBuffers([][]byte{nil, buffer}))
	require.NoError(t, appendFile.Close())

	write, err := queue.SubmitWritevFixedAt(1, 1, [][]byte{buffer[4:6], nil, buffer[:2]}, 1)
	require.NoError(t, err)
	_, err = queue.UpdateFiles(1, []*os.File{nil})
	require.ErrorIs(t, err, test.ErrBusy)
	_, err = queue.UpdateBuffers(1, [][]byte{nil})
	require.ErrorIs(t, err, test.ErrBusy)
	runtime.GC()
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: write, N: 4}, result)
	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "0abcd5", string(content))

	ids, err := queue.SubmitBatch(uring.ReadvFixedAt(1, 1, [][]byte{buffer[10:12], buffer[7:9]}, 3))
	require.NoError(t, err)
	require.Len(t, ids, 1)
	require.ErrorIs(t, queue.UnregisterFiles(), test.ErrBusy)
	require.ErrorIs(t, queue.UnregisterBuffers(), test.ErrBusy)
	result, err = queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: ids[0], N: 3}, result)
	require.Equal(t, "cd--ab?5??cd", string(buffer))
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
	require.NoError(t, queue.UnregisterFiles())
	require.NoError(t, queue.UnregisterBuffers())
}

func TestFixedVectorsRejectSlicesOutsideSelectedSlot(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedVectorIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("ok")
	require.NoError(t, err)
	backing := make([]byte, 8)
	registered := backing[2:6]
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{registered, backing[6:]}))

	for _, scenario := range []struct {
		name   string
		buffer []byte
	}{
		{name: "starts before slot", buffer: backing[1:3]},
		{name: "extends past slot", buffer: backing[5:7]},
		{name: "another slot", buffer: backing[6:]},
		{name: "unregistered storage", buffer: []byte{0}},
		{name: "empty transfer"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			id, err := queue.SubmitReadvFixedAt(0, 0, [][]byte{scenario.buffer}, 0)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Zero(t, id)
		})
	}
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)

	replacement := make([]byte, 2)
	count, err := queue.UpdateBuffers(0, [][]byte{replacement})
	require.NoError(t, err)
	require.Equal(t, 1, count)
	id, err := queue.SubmitReadvFixedAt(0, 0, [][]byte{registered[:1]}, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)
	id, err = queue.SubmitReadvFixedAt(0, 0, [][]byte{replacement}, 0)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 2}, result)
	require.Equal(t, "ok", string(replacement))
}

func TestFixedVectorSubmissionRequiresPopulatedSlotAndQueueSpace(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	buffer := []byte{0}
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{nil, buffer}))

	id, err := queue.SubmitReadvFixedAt(0, 0, [][]byte{buffer}, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)

	write, err := queue.SubmitWriteAt(file, []byte("x"), 0)
	require.NoError(t, err)
	id, err = queue.SubmitReadvFixedAt(0, 1, [][]byte{buffer}, 0)
	require.ErrorIs(t, err, uring.ErrQueueFull)
	require.Zero(t, id)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: write, N: 1}, result)
}

func TestOversizedFixedVectorRejectsEntireBatch(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	block := make([]byte, 2<<20)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{block}))

	// Reuse the registered block to exceed MAX_RW_COUNT by exactly one byte.
	buffers := make([][]byte, 1024)
	for index := range buffers {
		buffers[index] = block
	}
	buffers[len(buffers)-1] = block[:len(block)-os.Getpagesize()+1]

	ids, err := queue.SubmitBatch(
		uring.WriteAt(file, []byte("staged"), 0),
		uring.ReadvFixedAt(0, 0, buffers, 0),
	)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	_, err = queue.WaitTimeout(time.Second)
	require.ErrorIs(t, err, uring.ErrNoPending)
	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Empty(t, content)
}

func TestDeniedFixedVectorProbeLeavesTablesUsable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.IncludeFixedVectorIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedVectorIO)
	file := test.TempFile(t, 1)
	buffer := [][]byte{{0}}
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers(buffer))

	refuse := func() {
		test.RefuseIOUringRegister(t)
		id, err := queue.SubmitReadvFixedAt(0, 0, buffer, 0)
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Zero(t, id)

		id, err = queue.SubmitReadFixedAt(0, 0, 1, 0)
		require.NoError(t, err)
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		require.Equal(t, uring.Completion{ID: id, N: 1}, result)
	}
	test.LockedThread(t, refuse)

	id, err := queue.SubmitReadvFixedAt(0, 0, buffer, 0)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 1}, result)
}
