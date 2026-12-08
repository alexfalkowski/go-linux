//go:build linux

package mqueue_test

import (
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/epoll"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mqueue"
	"github.com/stretchr/testify/require"
)

func TestFailedCreateAtDescriptorLimitLeavesNoName(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	options := mqueue.CreateOptions{Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600}
	freeSlot := test.ExhaustDescriptors(t)
	failed, err := mqueue.New(name, options)
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)
	require.Nil(t, failed)
	require.ErrorIs(t, mqueue.Unlink(name), test.ErrNotExist, "failed creation left no name")

	slot := freeSlot()
	queue := newQueue(t, name, options)
	test.CloseOnExec(t, slot)
	require.NoError(t, queue.Close())
	require.ErrorIs(t, test.DescriptorError(slot), test.ErrBadDescriptor, "Close releases the acquired descriptor")
}

func TestCloseLetsAnAdmittedReceiveFinish(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	before := test.Descriptors(t)
	queue := newQueue(t, name, mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	fd := test.NewDescriptor(t, before)
	writer, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.WriteOnly, Blocking: mqueue.Nonblocking})
	require.NoError(t, err)
	test.Cleanup(t, writer)

	started := make(chan int, 1)
	buffer := make([]byte, 4)
	pending := test.StartRead(t, func() (mqueue.Priority, error) {
		started <- test.LockThread()
		_, priority, err := queue.Receive(buffer)
		return priority, err
	})
	test.WaitForQueueReceive(t, test.Receive(t, started), fd)

	require.NoError(t, queue.Close())
	_, err = queue.Attributes()
	require.ErrorIs(t, err, os.ErrClosed)
	_, _, err = queue.Receive(buffer)
	require.ErrorIs(t, err, os.ErrClosed)
	require.ErrorIs(t, queue.Send(nil, 0), os.ErrClosed)
	_, err = queue.SetBlocking(mqueue.Nonblocking)
	require.ErrorIs(t, err, os.ErrClosed)
	require.ErrorIs(t, queue.Close(), os.ErrClosed)
	require.NoError(t, test.DescriptorError(fd), "the admitted receive still holds the descriptor")

	require.NoError(t, mqueue.Unlink(name))
	require.NoError(t, writer.Send([]byte("done"), 9))
	received := test.Receive(t, pending)
	require.NoError(t, received.Err)
	require.Equal(t, mqueue.Priority(9), received.Value)
	require.Equal(t, "done", string(buffer))
	require.ErrorIs(t, test.DescriptorError(fd), test.ErrBadDescriptor, "the last operation released the descriptor")
}

func TestZeroQueueOwnsNothing(t *testing.T) {
	var queue mqueue.Queue
	require.ErrorIs(t, queue.Close(), os.ErrInvalid)
	require.ErrorIs(t, queue.Send(nil, 0), os.ErrInvalid)
	_, _, err := queue.Receive(nil)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = queue.Attributes()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = queue.SetBlocking(mqueue.Nonblocking)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, queue.SendTimed(nil, 0, time.Now()), os.ErrInvalid)
	_, _, err = queue.ReceiveTimed(nil, time.Now())
	require.ErrorIs(t, err, os.ErrInvalid)
	registration, err := queue.Register(new(epoll.Poller), epoll.Readable)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, registration)
	observer, err := queue.Notify()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, observer)
	require.ErrorIs(t, queue.ReserveNotification(), os.ErrInvalid)
	require.ErrorIs(t, queue.CancelNotification(), os.ErrInvalid)
}

func TestZeroNotificationOwnsNothing(t *testing.T) {
	var observer mqueue.Notification
	_, err := observer.Wait()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, observer.SetReadDeadline(time.Time{}), os.ErrInvalid)
	require.ErrorIs(t, observer.Close(), os.ErrInvalid)
}

func TestRejectsMalformedNames(t *testing.T) {
	for _, name := range []string{"", "without-slash", "/", "/.", "/..", "/nested/name", "/embedded\x00nul"} {
		t.Run(name, func(t *testing.T) {
			queue, err := mqueue.New(name, mqueue.CreateOptions{})
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, queue)
			queue, err = mqueue.Open(name, mqueue.OpenOptions{})
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, queue)
			require.ErrorIs(t, mqueue.Unlink(name), os.ErrInvalid)
		})
	}
}

func TestRejectsInvalidOptions(t *testing.T) {
	name := queueName()
	queue, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.Access(255)})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, queue)
	queue, err = mqueue.Open(name, mqueue.OpenOptions{Blocking: mqueue.BlockingMode(255)})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, queue)
	queue, err = mqueue.New(name, mqueue.CreateOptions{Permissions: os.ModeSymlink})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, queue)
	queue, err = mqueue.New(name, mqueue.CreateOptions{Limits: mqueue.Limits{MaxMessages: 1}})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, queue)
	var zero mqueue.Queue
	_, err = zero.SetBlocking(mqueue.BlockingMode(255))
	require.ErrorIs(t, err, os.ErrInvalid)
}
