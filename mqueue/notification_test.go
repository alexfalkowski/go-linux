//go:build linux

package mqueue_test

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/epoll"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mqueue"
	"github.com/stretchr/testify/require"
)

func TestNotificationRearmsBeforeDraining(t *testing.T) {
	args := os.Args
	if len(args) >= 3 && args[len(args)-3] == "notification-sender" {
		sendWithNotificationOccupied(t, args[len(args)-2], args[len(args)-1])
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	queue := newQueue(t, name, mqueue.CreateOptions{
		Open:   mqueue.OpenOptions{Blocking: mqueue.Nonblocking},
		Limits: mqueue.Limits{MaxMessages: 2, MessageSize: 4}, Permissions: 0o600,
	})
	first := observeNotification(t, queue)
	before := test.Descriptors(t)
	busy, err := queue.Notify()
	require.ErrorIs(t, err, test.ErrBusy)
	require.Nil(t, busy)
	require.Equal(t, before, test.Descriptors(t), "failed notification leaves no socket")

	runNotificationSender(t, name)
	require.NoError(t, first.SetReadDeadline(time.Now().Add(5*time.Second)))
	event, err := first.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.MessageArrival, event)
	_, err = first.Wait()
	require.ErrorIs(t, err, io.EOF)

	second := observeNotification(t, queue)
	require.NoError(t, first.Close(), "closing an old observer does not affect the new registration")
	require.NoError(t, queue.Send([]byte("more"), 3))
	require.NoError(t, second.SetReadDeadline(time.Now().Add(40*time.Millisecond)))
	_, err = second.Wait()
	require.ErrorIs(t, err, os.ErrDeadlineExceeded, "arming and sending while nonempty do not deliver")
	require.NoError(t, second.SetReadDeadline(time.Now().Add(5*time.Second)))
	buffer := make([]byte, 4)
	requireMessage(t, queue, buffer, "work", 7)
	requireMessage(t, queue, buffer, "more", 3)
	require.NoError(t, mqueue.Unlink(name))
	require.NoError(t, queue.Send([]byte("next"), 4))
	event, err = second.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.MessageArrival, event, "unlink leaves the original notification armed")
	requireMessage(t, queue, buffer, "next", 4)
}

func TestNotificationPollFailureLeavesRegistrationAvailable(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{Permissions: 0o600})
	test.RefusePollRegistration(t)
	before := test.DescriptorCount(t)

	observer, err := queue.Notify()
	test.NoResource(t, observer, err, os.ErrNoDeadline)
	require.Equal(t, before, test.DescriptorCount(t), "failed poll setup must release the notification socket")
	require.NoError(t, queue.ReserveNotification(), "failed poll setup must leave the notification slot free")
}

func TestWaitingReceiveTakesPrecedenceOverNotification(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	before := test.Descriptors(t)
	queue := newQueue(t, queueName(), mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	fd := test.NewDescriptor(t, before)
	observer := observeNotification(t, queue)
	started := make(chan int, 1)
	buffer := make([]byte, 4)
	pending := test.StartRead(t, func() (mqueue.Priority, error) {
		started <- test.LockThread()
		_, priority, err := queue.ReceiveTimed(buffer, time.Now().Add(5*time.Second))
		return priority, err
	})
	test.WaitForQueueReceive(t, test.Receive(t, started), fd)
	require.NoError(t, queue.Send([]byte("work"), 8))
	result := test.Receive(t, pending)
	require.NoError(t, result.Err)
	require.Equal(t, mqueue.Priority(8), result.Value)
	require.Equal(t, "work", string(buffer))

	require.ErrorIs(t, queue.ReserveNotification(), test.ErrBusy, "direct handoff leaves notification armed")
	require.NoError(t, queue.Send([]byte("next"), 9))
	event, err := observer.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.MessageArrival, event)
}

func TestSilentNotificationReservationAndCancellation(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	require.NoError(t, queue.ReserveNotification())
	busy, err := queue.Notify()
	require.ErrorIs(t, err, test.ErrBusy)
	require.Nil(t, busy)
	require.NoError(t, queue.Send([]byte("work"), 7))
	require.NoError(t, queue.ReserveNotification(), "the first transition released the silent reservation")
	require.NoError(t, queue.CancelNotification())
	observer := observeNotification(t, queue)
	require.NoError(t, queue.CancelNotification())
	event, err := observer.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.NotificationRemoved, event)
	require.NoError(t, queue.CancelNotification(), "cancelling an absent registration succeeds")
	requireMessage(t, queue, make([]byte, 4), "work", 7)
}

func TestQueueDescriptorCloseRemovesNotification(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	poller, err := epoll.New()
	require.NoError(t, err)
	test.Cleanup(t, poller)
	first := observeNotification(t, queue)
	registration, err := queue.Register(poller, epoll.Readable)
	require.NoError(t, err)
	test.Cleanup(t, registration)
	require.ErrorIs(t, queue.ReserveNotification(), test.ErrBusy, "registering with epoll preserves the armed notification")

	require.NoError(t, registration.Close())
	event, err := first.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.NotificationRemoved, event, "closing an epoll duplicate removes the process registration")

	second := observeNotification(t, queue)
	require.NoError(t, queue.Close())
	event, err = second.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.NotificationRemoved, event, "closing the queue removes the process registration")
}

func TestNotificationObserverCloseLeavesRegistrationArmed(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{Permissions: 0o600})
	observer := observeNotification(t, queue)
	pending := test.StartRead(t, observer.Wait)
	require.NoError(t, observer.Close())
	require.ErrorIs(t, test.Receive(t, pending).Err, os.ErrClosed)
	require.ErrorIs(t, observer.SetReadDeadline(time.Time{}), os.ErrClosed)
	require.ErrorIs(t, observer.Close(), os.ErrClosed)
	require.ErrorIs(t, queue.ReserveNotification(), test.ErrBusy, "closing the observer keeps the registration armed")
	require.NoError(t, queue.CancelNotification())
	next := observeNotification(t, queue)
	require.NoError(t, queue.Send(nil, 0))
	event, err := next.Wait()
	require.NoError(t, err)
	require.Equal(t, mqueue.MessageArrival, event)
}

func runNotificationSender(t *testing.T, name string) {
	t.Helper()
	ctx, command := test.Command(t, t.Name(), "-test.v", "--", "notification-sender", name, test.IPCNamespaceID(t))
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "sender exceeded its time bound")
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: "+t.Name()+" (")
}

func sendWithNotificationOccupied(t *testing.T, name, namespace string) {
	t.Helper()
	test.RecordChildCoverage(t)
	require.Equal(t, namespace, test.IPCNamespaceID(t), "sender shares the queue's IPC namespace")
	sender, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.WriteOnly, Blocking: mqueue.Nonblocking})
	require.NoError(t, err)
	test.Cleanup(t, sender)
	require.ErrorIs(t, sender.ReserveNotification(), test.ErrBusy, "another process owns the registration")
	require.NoError(t, sender.CancelNotification(), "a different process cannot remove the registration")
	require.NoError(t, sender.Send([]byte("work"), 7))
}

func observeNotification(t *testing.T, queue *mqueue.Queue) *mqueue.Notification {
	t.Helper()
	observer, err := queue.Notify()
	require.NoError(t, err)
	test.Cleanup(t, observer)
	require.NoError(t, observer.SetReadDeadline(time.Now().Add(5*time.Second)))
	return observer
}
