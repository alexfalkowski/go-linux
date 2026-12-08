//go:build linux

package uring_test

import (
	"math"
	"os"
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/uring"
	"github.com/stretchr/testify/require"
)

func TestTimeoutExpiresInSelectedClock(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	clocks := []struct {
		name  string
		clock uring.TimeoutClock
	}{
		{name: "monotonic", clock: uring.Monotonic},
		{name: "boottime", clock: uring.Boottime},
		{name: "realtime", clock: uring.Realtime},
	}
	for _, scenario := range clocks {
		t.Run(scenario.name, func(t *testing.T) {
			const delay = 10 * time.Millisecond
			start := time.Now()
			id, err := queue.SubmitTimeout(delay, scenario.clock)
			require.NoError(t, err)

			result, err := queue.WaitTimeout(time.Second)
			require.NoError(t, err)
			require.Equal(t, id, result.ID)
			require.ErrorIs(t, result.Err, test.ErrTimerExpired)
			require.Zero(t, result.N)
			require.GreaterOrEqual(t, time.Since(start), delay)
		})
	}
}

func TestAbsoluteTimeoutUsesSelectedClockOrigin(t *testing.T) {
	test.RequireIOUring(t, testenv.OrdinaryIO)
	clocks := []struct {
		name  string
		id    int32
		clock uring.TimeoutClock
	}{
		{name: "monotonic", clock: uring.Monotonic, id: test.MonotonicClockID},
		{name: "boottime", clock: uring.Boottime, id: test.BoottimeClockID},
		{name: "realtime", clock: uring.Realtime, id: test.RealtimeClockID},
	}
	for _, scenario := range clocks {
		t.Run(scenario.name, func(t *testing.T) {
			test.RequireUnshiftedClock(t, scenario.id)
			if !test.IOUringProcess(t, testenv.OrdinaryIO) {
				return
			}

			queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
			deadline := test.ClockNanoseconds(t, scenario.id) + int64(20*time.Millisecond)
			instant := uring.TimeoutInstant{
				Clock: scenario.clock, Seconds: deadline / int64(time.Second), Nanoseconds: deadline % int64(time.Second),
			}

			id, err := queue.SubmitTimeoutAt(instant)
			require.NoError(t, err)

			result, err := queue.WaitTimeout(time.Second)
			require.NoError(t, err)
			require.Equal(t, id, result.ID)
			require.ErrorIs(t, result.Err, test.ErrTimerExpired)
			require.GreaterOrEqual(t, test.ClockNanoseconds(t, scenario.id), deadline)
		})
	}
}

func TestTimeoutRejectsInvalidClockAndTimestamps(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	const unknownClock = uring.TimeoutClock(255)

	id, err := queue.SubmitTimeout(time.Second, unknownClock)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)
	id, err = queue.SubmitTimeout(-time.Second, uring.Monotonic)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)

	cases := []struct {
		name     string
		err      error
		deadline uring.TimeoutInstant
	}{
		{name: "negative seconds", deadline: uring.TimeoutInstant{Seconds: -1}, err: os.ErrInvalid},
		{name: "negative nanoseconds", deadline: uring.TimeoutInstant{Nanoseconds: -1}, err: os.ErrInvalid},
		{name: "unnormalized nanoseconds", deadline: uring.TimeoutInstant{Nanoseconds: int64(time.Second)}, err: os.ErrInvalid},
		{name: "overflow", deadline: uring.TimeoutInstant{Seconds: math.MaxInt64}, err: test.ErrOverflow},
	}
	for _, scenario := range cases {
		t.Run(scenario.name, func(t *testing.T) {
			id, err := queue.SubmitTimeoutAt(scenario.deadline)
			require.ErrorIs(t, err, scenario.err)
			require.Zero(t, id)
		})
	}
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestWaitTimeoutLeavesTimerPending(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	id, err := queue.SubmitTimeout(250*time.Millisecond, uring.Monotonic)
	require.NoError(t, err)

	result, err := queue.WaitTimeout(0)
	require.ErrorIs(t, err, test.ErrTimerExpired)
	require.Zero(t, result)
	const waitLimit = 15 * time.Millisecond
	start := time.Now()
	result, err = queue.WaitTimeout(waitLimit)
	require.ErrorIs(t, err, test.ErrTimerExpired)
	require.Zero(t, result)
	require.GreaterOrEqual(t, time.Since(start), waitLimit)

	result, err = queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, id, result.ID)
	require.ErrorIs(t, result.Err, test.ErrTimerExpired)
	_, err = queue.WaitTimeout(0)
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestWaitTimeoutRetainsPendingFileResources(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	before := test.Descriptors(t)
	buffer := make([]byte, 4096)
	bufferRef := weak.Make(&buffer[0])

	ids, err := queue.SubmitLinked(
		uring.TimeoutAfter(2*time.Second, uring.Monotonic),
		uring.WriteAt(file, buffer, 0),
	)
	require.NoError(t, err)
	require.Len(t, ids, 2)
	duplicate := test.NewDescriptor(t, before)
	require.NoError(t, file.Close())

	result, err := queue.WaitTimeout(10 * time.Millisecond)
	require.ErrorIs(t, err, test.ErrTimerExpired)
	require.Zero(t, result)
	runtime.GC()
	require.NotNil(t, bufferRef.Value())
	require.Equal(t, file.Name(), test.Descriptors(t)[duplicate])

	for {
		result, err = queue.Wait()
		require.NoError(t, err)
		if result.ID == ids[1] {
			require.ErrorIs(t, result.Err, test.ErrCanceled)
			break
		}
		require.Equal(t, ids[0], result.ID)
		require.ErrorIs(t, result.Err, test.ErrTimerExpired)
		require.Equal(t, file.Name(), test.Descriptors(t)[duplicate])
	}
	require.NotContains(t, test.Descriptors(t), duplicate)
}

func TestCancelPendingTimeoutAtFullDepth(t *testing.T) {
	if !test.IOUringProcess(t, testenv.CancellationIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.CancellationIO)
	target, err := queue.SubmitTimeout(2*time.Second, uring.Boottime)
	require.NoError(t, err)

	cancel, err := queue.SubmitCancel(target)
	require.NoError(t, err)

	results := make(map[uring.RequestID]error)
	for range 2 {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		require.NotContains(t, results, result.ID)
		results[result.ID] = result.Err
	}
	require.Contains(t, results, cancel)
	require.NoError(t, results[cancel])
	require.ErrorIs(t, results[target], test.ErrCanceled)
}

func TestCompletedLinkTargetDisarmsItsTimeoutAndContinuesChain(t *testing.T) {
	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	deadline := time.Now().Add(2 * time.Second)

	ids, err := queue.SubmitLinked(
		uring.WriteAt(file, []byte("written"), 0),
		uring.LinkTimeoutAt(uring.TimeoutInstant{
			Clock: uring.Realtime, Seconds: deadline.Unix(), Nanoseconds: int64(deadline.Nanosecond()),
		}),
		uring.Sync(file, uring.SyncData),
	)
	require.NoError(t, err)
	require.Len(t, ids, 3)

	results := make(map[uring.RequestID]uring.Completion)
	for range 3 {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		require.NotContains(t, results, result.ID)
		results[result.ID] = result
	}
	require.Equal(t, uring.Completion{ID: ids[0], N: 7}, results[ids[0]])
	require.ErrorIs(t, results[ids[1]].Err, test.ErrCanceled)
	require.Equal(t, uring.Completion{ID: ids[2]}, results[ids[2]])
}

func TestLinkedTimeoutExpiryCancelsTargetAndFollowingWrite(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)

	ids, err := queue.SubmitLinked(
		uring.TimeoutAfter(2*time.Second, uring.Monotonic),
		uring.LinkTimeout(15*time.Millisecond, uring.Boottime),
		uring.WriteAt(file, []byte("canceled"), 0),
	)
	require.NoError(t, err)
	require.Len(t, ids, 3)

	results := make(map[uring.RequestID]error)
	for range 3 {
		result, err := queue.WaitTimeout(time.Second)
		require.NoError(t, err)
		require.NotContains(t, results, result.ID)
		results[result.ID] = result.Err
	}
	require.ErrorIs(t, results[ids[0]], test.ErrCanceled)
	require.ErrorIs(t, results[ids[1]], test.ErrTimerExpired)
	require.ErrorIs(t, results[ids[2]], test.ErrCanceled)
	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Empty(t, content)
}

func TestLinkedTimeoutRequiresAnImmediateTarget(t *testing.T) {
	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	write := uring.WriteAt(file, []byte("data"), 0)
	limit := uring.LinkTimeout(time.Second, uring.Monotonic)

	ids, err := queue.SubmitLinked(limit, write)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	ids, err = queue.SubmitLinked(write, limit, limit)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ids)
	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}
