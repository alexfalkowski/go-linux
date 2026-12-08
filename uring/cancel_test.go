//go:build linux

package uring_test

import (
	"errors"
	"os"
	"runtime"
	"testing"
	"weak"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestCancelRejectsZeroTarget(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)

	id, err := queue.SubmitCancel(0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)
}

func TestCancelHasItsOwnSlotAtFullIODepth(t *testing.T) {
	file := test.TempFile(t, 1)
	before := test.Descriptors(t)
	queue := test.IOUringQueue(t, 1, testenv.CancellationIO)
	ring := test.NewDescriptor(t, before)
	buffer := make([]byte, 1)
	target, err := queue.SubmitReadAt(file, buffer, 0)
	require.NoError(t, err)
	test.Readable(t, ring)

	cancel, err := queue.SubmitCancel(target)
	require.NoError(t, err)
	require.NotEqual(t, target, cancel)

	id, err := queue.SubmitCancel(target)
	require.ErrorIs(t, err, uring.ErrQueueFull)
	require.Zero(t, id)

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: target, N: 1}, result)

	id, err = queue.SubmitCancel(target)
	require.ErrorIs(t, err, uring.ErrQueueFull)
	require.Zero(t, id)

	result, err = queue.Wait()
	require.NoError(t, err)
	require.Equal(t, cancel, result.ID)
	require.ErrorIs(t, result.Err, test.ErrNotExist)

	cancel, err = queue.SubmitCancel(target)
	require.NoError(t, err)
	result, err = queue.Wait()
	require.NoError(t, err)
	require.Equal(t, cancel, result.ID)
	require.ErrorIs(t, result.Err, test.ErrNotExist)
}

func TestCancelProbeDenialLeavesTargetAvailable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	target, err := queue.SubmitReadAt(file, make([]byte, 1), 0)
	require.NoError(t, err)

	test.LockedThread(t, func() {
		test.RefuseIOUringRegister(t)
		id, err := queue.SubmitCancel(target)
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Zero(t, id)
	})

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: target, N: 1}, result)
}

func TestCancelRaceKeepsBothOutcomes(t *testing.T) {
	if !test.IOUringProcess(t, testenv.CancellationIO) {
		return
	}

	file := test.TempFile(t, 1)
	before := test.Descriptors(t)
	queue := test.IOUringQueue(t, 1, testenv.CancellationIO)
	target, err := queue.SubmitReadAt(file, make([]byte, 1), 0)
	require.NoError(t, err)

	cancel, err := queue.SubmitCancel(target)
	require.NoError(t, err)
	runtime.GC()

	results := make(map[uring.RequestID]uring.Completion)
	for range 2 {
		result, err := queue.Wait()
		require.NoError(t, err)
		require.NotContains(t, results, result.ID)
		results[result.ID] = result
	}
	require.Contains(t, results, target)
	require.Contains(t, results, cancel)
	cancelResult := results[cancel]
	require.Zero(t, cancelResult.N)
	targetResult := results[target]
	switch {
	case cancelResult.Err == nil:
		require.ErrorIs(t, targetResult.Err, test.ErrCanceled)
	case errors.Is(cancelResult.Err, test.ErrNotExist):
		require.Equal(t, uring.Completion{ID: target, N: 1}, targetResult)
	default:
		require.ErrorIs(t, cancelResult.Err, test.ErrAlreadyInProgress)
		if targetResult.Err == nil {
			require.Equal(t, 1, targetResult.N)
		} else {
			require.ErrorIs(t, targetResult.Err, test.ErrCanceled)
		}
	}
	require.NoError(t, queue.Close())
	require.Equal(t, before, test.Descriptors(t))
}

func TestCancelRetainsResourcesUntilTargetCompletion(t *testing.T) {
	if !test.IOUringProcess(t, testenv.CancellationIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.CancellationIO)
	file := test.TempFile(t, 1)
	before := test.Descriptors(t)

	// Observe the buffer after submission without keeping it alive in the test.
	buffer := make([]byte, 4096)
	bufferRef := weak.Make(&buffer[0])
	target, err := queue.SubmitReadAt(file, buffer, 0)
	require.NoError(t, err)
	duplicate := test.NewDescriptor(t, before)

	cancel, err := queue.SubmitCancel(target)
	require.NoError(t, err)

	for range 2 {
		runtime.GC()
		require.NotNil(t, bufferRef.Value(), "the unread target must retain its buffer")
		require.Contains(t, test.Descriptors(t), duplicate)

		completion, err := queue.Wait()
		require.NoError(t, err)
		if completion.ID == target {
			require.NotContains(t, test.Descriptors(t), duplicate)
			return
		}
		require.Equal(t, cancel, completion.ID)
	}
	require.Fail(t, "missing target completion")
}

func TestCancelWakesBlockedWaitAtFullIODepth(t *testing.T) {
	if !test.IOUringWorkerLimitProcess(t, testenv.CancellationIO) {
		return
	}

	file := test.TempFile(t, 1)
	before := test.Descriptors(t)
	queue := test.IOUringQueue(t, 1, testenv.CancellationIO)

	// Probe before the test so the first timed attempt only submits I/O.
	cancel, err := queue.SubmitCancel(1)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, cancel, result.ID)
	require.ErrorIs(t, result.Err, test.ErrNotExist)

	// Linux eventually gives up spawning the worker. Retry if that happens
	// before this process is scheduled to observe the waiter and cancel.
	var canceledWhileWaiting bool
	for range 8 {
		test.LockedThread(t, func() {
			canceledWhileWaiting = cancelWhileWaiting(t, queue, file)
		})
		if canceledWhileWaiting {
			break
		}
	}
	require.True(t, canceledWhileWaiting, "Linux must accept cancellation while Wait is in io_uring_enter")

	runtime.GC()
	require.NoError(t, queue.Close())
	require.Equal(t, before, test.Descriptors(t))
}

func cancelWhileWaiting(t *testing.T, queue *uring.Queue, file *os.File) bool {
	t.Helper()
	start := make(chan struct{})
	thread := make(chan int, 1)
	results := make(chan test.ReadResult[uring.Completion], 1)
	go func() {
		thread <- test.LockThread()
		<-start
		result, err := queue.Wait()
		results <- test.ReadResult[uring.Completion]{Value: result, Err: err}
	}()
	tid := test.Receive(t, thread)
	defer close(start)

	restore := test.DelayIOUringWorkers(t)
	defer restore()
	target, err := queue.SubmitReadAt(file, make([]byte, 1), 0)
	require.NoError(t, err)
	start <- struct{}{}
	waiting := test.IOUringWaitEntered(tid)
	cancel, err := queue.SubmitCancel(target)
	require.NoError(t, err)
	restore()

	first := test.Receive(t, results)
	require.NoError(t, first.Err)
	second, err := queue.Wait()
	require.NoError(t, err)
	targetResult, cancelResult := first.Value, second
	if first.Value.ID == cancel {
		targetResult, cancelResult = second, first.Value
	}
	require.Equal(t, target, targetResult.ID)
	require.ErrorIs(t, targetResult.Err, test.ErrCanceled)
	require.Equal(t, cancel, cancelResult.ID)
	if cancelResult.Err != nil {
		require.ErrorIs(t, cancelResult.Err, test.ErrNotExist)
	}
	return waiting && cancelResult.Err == nil
}
