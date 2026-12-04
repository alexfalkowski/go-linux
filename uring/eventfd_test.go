//go:build linux

package uring_test

import (
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/epoll"
	"github.com/alexfalkowski/go-linux/v2/eventfd"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/uring"
	"github.com/stretchr/testify/require"
)

func TestCompletionEventWakesEpollAndLeavesTheCompletionAvailable(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.EventFDIO)
	counter := test.Counter(t, 0, eventfd.Default)
	poller := test.Poller(t)
	registration, err := counter.Register(poller, epoll.Readable)
	require.NoError(t, err)
	test.Cleanup(t, registration)
	require.NoError(t, queue.RegisterEventFD(counter))
	events := make([]epoll.Event, 1)

	n, err := poller.Wait(events, 0)
	require.NoError(t, err)
	require.Zero(t, n)

	reader, writer := test.Pipe(t)
	id, err := queue.SubmitPoll(reader, uring.Readable)
	require.NoError(t, err)
	_, err = writer.WriteString("ready")
	require.NoError(t, err)

	n, err = poller.Wait(events, time.Second)
	require.NoError(t, err)
	require.Equal(t, []epoll.Event{{Registration: registration, Events: epoll.Readable}}, events[:n])
	require.NoError(t, counter.SetReadDeadline(time.Now().Add(time.Second)))
	count, err := counter.ReadValue()
	require.NoError(t, err)
	require.Positive(t, count)

	result, err := queue.WaitTimeout(0)
	require.NoError(t, err)
	require.NoError(t, result.Err)
	require.Equal(t, id, result.ID)
	require.Equal(t, uring.Readable, result.PollEvents())
}

func TestCompletionEventRegistrationOutlivesTheCounterHandle(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.EventFDIO)
	counter := test.Counter(t, 0, eventfd.Default)
	poller := test.Poller(t)
	registration, err := counter.Register(poller, epoll.Readable)
	require.NoError(t, err)
	test.Cleanup(t, registration)
	require.NoError(t, queue.RegisterEventFD(counter))
	require.NoError(t, counter.Close())
	file := test.TempFile(t, 0)

	id, err := queue.SubmitWriteAt(file, []byte{1}, 0)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.NoError(t, result.Err)
	require.Equal(t, id, result.ID)

	events := make([]epoll.Event, 1)
	n, err := poller.Wait(events, time.Second)
	require.NoError(t, err)
	require.Equal(t, []epoll.Event{{Registration: registration, Events: epoll.Readable}}, events[:n])
}

func TestUnregisterEventFDStopsFutureSignalsAndLeavesTheCounterOpen(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.EventFDIO)
	counter := test.Counter(t, 0, eventfd.Default)
	file := test.TempFile(t, 0)
	require.NoError(t, queue.RegisterEventFD(counter))
	require.NoError(t, queue.UnregisterEventFD())

	id, err := queue.SubmitWriteAt(file, []byte{1}, 0)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 1}, result)

	require.NoError(t, counter.Add(7))
	require.NoError(t, counter.SetReadDeadline(time.Now().Add(time.Second)))
	require.Equal(t, uint64(7), test.Value(t, counter.ReadValue))
	require.ErrorIs(t, queue.UnregisterEventFD(), test.ErrNoDeviceOrAddress)
}

func TestQueueCloseLeavesItsRegisteredCounterUsable(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.EventFDIO)
	counter := test.Counter(t, 0, eventfd.Default)
	require.NoError(t, queue.RegisterEventFD(counter))

	require.NoError(t, queue.Close())
	require.NoError(t, counter.Add(3))
	require.NoError(t, counter.SetReadDeadline(time.Now().Add(time.Second)))
	require.Equal(t, uint64(3), test.Value(t, counter.ReadValue))
}

func TestRegisterEventFDRejectsASecondCounter(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.EventFDIO)
	first := test.Counter(t, 0, eventfd.Default)
	second := test.Counter(t, 7, eventfd.Default)
	file := test.TempFile(t, 0)
	require.NoError(t, queue.RegisterEventFD(first))

	require.ErrorIs(t, queue.RegisterEventFD(second), test.ErrBusy)
	id, err := queue.SubmitWriteAt(file, []byte{1}, 0)
	require.NoError(t, err)
	result, err := queue.WaitTimeout(time.Second)
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 1}, result)

	require.NoError(t, first.SetReadDeadline(time.Now().Add(time.Second)))
	require.NoError(t, second.SetReadDeadline(time.Now().Add(time.Second)))
	require.Positive(t, test.Value(t, first.ReadValue), "the first registration still receives signals")
	require.Equal(t, uint64(7), test.Value(t, second.ReadValue), "registration failure leaves the second counter unchanged")
}

func TestRegisterEventFDRejectsUnavailableCounters(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	closed := test.Counter(t, 0, eventfd.Default)
	require.NoError(t, closed.Close())

	require.ErrorIs(t, queue.RegisterEventFD(nil), os.ErrInvalid)
	require.ErrorIs(t, queue.RegisterEventFD(new(eventfd.Counter)), os.ErrInvalid)
	require.ErrorIs(t, queue.RegisterEventFD(closed), os.ErrClosed)
}
