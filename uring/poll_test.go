//go:build linux

package uring_test

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestPollDoesNotCheckReadinessInline(t *testing.T) {
	if !test.IOUringWorkerLimitProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	reader, writer := test.Pipe(t)
	_, err := writer.WriteString("ready")
	require.NoError(t, err)

	// An inline poll would immediately report Readable. Linux cancels
	// queued work when it exhausts its attempts to start a worker.
	test.LockThread()
	restore := test.DelayIOUringWorkers(t)
	defer restore()

	id, err := queue.SubmitPoll(reader, uring.Readable)
	require.NoError(t, err)
	require.NotZero(t, id)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, id, result.ID)
	require.ErrorIs(t, result.Err, test.ErrCanceled)
	require.Zero(t, result.PollEvents())
}

func TestPollWaitsForPipeDataWithoutReadingIt(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	reader, writer := test.Pipe(t)

	id, err := queue.SubmitPoll(reader, uring.Readable)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Millisecond)
	require.ErrorIs(t, err, test.ErrTimerExpired)
	require.Zero(t, result)

	_, err = writer.WriteString("ready")
	require.NoError(t, err)
	result, err = queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.NoError(t, result.Err)
	require.Equal(t, id, result.ID)
	require.Equal(t, uring.Readable, result.PollEvents())

	var data [5]byte
	_, err = io.ReadFull(reader, data[:])
	require.NoError(t, err)
	require.Equal(t, "ready", string(data[:]))
}

func TestPollReportsHangupWithNoInterests(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	reader, writer := test.Pipe(t)

	id, err := queue.SubmitPoll(reader, 0)
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.NoError(t, result.Err)
	require.Equal(t, id, result.ID)
	require.Equal(t, uring.Hangup, result.PollEvents())
}

func TestPollRetainsTheReadEndAfterCallerClosesIt(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	before := test.Descriptors(t)
	reader, writer := test.Pipe(t)

	id, err := queue.SubmitPoll(reader, uring.Readable)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	_, err = writer.WriteString("ready")
	require.NoError(t, err)

	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.NoError(t, result.Err)
	require.Equal(t, id, result.ID)
	require.Equal(t, uring.Readable, result.PollEvents())

	require.NoError(t, writer.Close())
	require.Equal(t, before, test.Descriptors(t))
}

func TestLinkedTimeoutStopsPendingPoll(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	reader, _ := test.Pipe(t)

	ids, err := queue.SubmitLinked(uring.Poll(reader, uring.Readable), uring.LinkTimeout(10*time.Millisecond, uring.Monotonic))
	require.NoError(t, err)
	require.Len(t, ids, 2)

	results := make(map[uring.RequestID]uring.Completion)
	for range ids {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		results[result.ID] = result
	}
	require.ErrorIs(t, results[ids[0]].Err, test.ErrCanceled)
	require.Zero(t, results[ids[0]].PollEvents())
	require.ErrorIs(t, results[ids[1]].Err, test.ErrTimerExpired)
}

func TestCancelStopsPendingPollBeforeQueueClose(t *testing.T) {
	if !test.IOUringProcess(t, testenv.CancellationIO) {
		return
	}

	reader, _ := test.Pipe(t)
	before := test.Descriptors(t)
	queue := test.IOUringQueue(t, 1, testenv.CancellationIO)
	ring := test.NewDescriptor(t, before)

	submitAndCancelPoll(t, queue, reader, ring)
	require.NoError(t, queue.Close())
	require.Equal(t, before, test.Descriptors(t))
}

func TestCancelStopsPendingPollBeforeWorkerCleanup(t *testing.T) {
	test.RequireIOUring(t, testenv.IncludeFixedIO)
	if !test.IOUringProcess(t, testenv.CancellationIO) {
		return
	}

	reader, _ := test.Pipe(t)
	file := test.TempFile(t, 0)
	before := test.Descriptors(t)
	queue, err := uring.New(1)
	require.NoError(t, err)
	test.Cleanup(t, queue)
	ring := test.NewDescriptor(t, before)
	page := []byte("page")
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{page}))
	test.RequireIOUringRegistrations(t, ring, 1, 1)

	writeID, err := queue.SubmitWriteFixedAt(0, 0, len(page), 0)
	require.NoError(t, err)
	written, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: writeID, N: len(page)}, written)

	submitAndCancelPoll(t, queue, reader, ring)

	require.NoError(t, queue.UnregisterBuffers())
	require.NoError(t, queue.UnregisterFiles())
	test.RequireIOUringRegistrations(t, ring, 0, 0)
	require.NoError(t, queue.Close())
	require.Equal(t, before, test.Descriptors(t))
	contents, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, page, contents)
}

func TestPollRejectsInvalidInputs(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	reader, _ := test.Pipe(t)
	const unknownInterest = uring.PollEvents(1 << 20)

	id, err := queue.SubmitPoll(nil, uring.Readable)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)
	id, err = queue.SubmitPoll(reader, unknownInterest)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)

	require.NoError(t, reader.Close())
	id, err = queue.SubmitPoll(reader, uring.Readable)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, id)
}

func TestRefusedPollReleasesItsDuplicate(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	reader, writer := test.Pipe(t)
	before := test.Descriptors(t)
	test.LockThread()
	test.RefuseIOUringEnter(t)

	id, err := queue.SubmitPoll(reader, uring.Readable)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Zero(t, id)
	require.Equal(t, before, test.Descriptors(t))

	_, err = writer.WriteString("x")
	require.NoError(t, err)
	var data [1]byte
	_, err = io.ReadFull(reader, data[:])
	require.NoError(t, err)
	require.Equal(t, "x", string(data[:]))
}

func submitAndCancelPoll(t *testing.T, queue *uring.Queue, reader *os.File, ring int) {
	t.Helper()
	pollID, err := queue.SubmitPoll(reader, uring.Readable)
	require.NoError(t, err)
	test.WaitForIOUringPoll(t, ring)

	cancelID, err := queue.SubmitCancel(pollID)
	require.NoError(t, err)
	results := make(map[uring.RequestID]uring.Completion)
	for range 2 {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		results[result.ID] = result
	}
	require.ErrorIs(t, results[pollID].Err, test.ErrCanceled)
	require.Equal(t, uring.Completion{ID: cancelID}, results[cancelID])
}
