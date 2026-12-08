//go:build linux

package mqueue_test

import (
	"crypto/rand"
	"errors"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mqueue"
	"github.com/stretchr/testify/require"
)

func TestOrdersMessagesFromAnotherProcess(t *testing.T) {
	args := os.Args
	if len(args) >= 3 && args[len(args)-3] == "send-messages" {
		sendMessages(t, args[len(args)-2], args[len(args)-1])
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	limits := mqueue.Limits{MaxMessages: 4, MessageSize: 16}
	receiver := newQueue(t, name, mqueue.CreateOptions{
		Open: mqueue.OpenOptions{Access: mqueue.ReadOnly, Blocking: mqueue.Nonblocking}, Limits: limits, Permissions: 0o600,
	})
	ctx, command := test.Command(t, t.Name(), "-test.v", "--", "send-messages", name, test.IPCNamespaceID(t))
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "producer exceeded its time bound")
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: "+t.Name()+" (")

	attributes, err := receiver.Attributes()
	require.NoError(t, err)
	require.Equal(t, mqueue.Attributes{Limits: limits, Messages: 4, Nonblocking: true}, attributes)

	buffer := make([]byte, limits.MessageSize)
	requireMessage(t, receiver, buffer, "urgent-1", 32767)
	requireMessage(t, receiver, buffer, "urgent-2", 32767)
	requireMessage(t, receiver, buffer, "", 7)
	requireMessage(t, receiver, buffer, "routine", 0)
}

func TestClosePreservesNameAndUnlinkPreservesOpenOwners(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	options := mqueue.CreateOptions{
		Open: mqueue.OpenOptions{Blocking: mqueue.Nonblocking}, Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 8}, Permissions: 0o600,
	}
	original := newQueue(t, name, options)
	require.NoError(t, original.Send([]byte("original"), 5))
	require.NoError(t, original.Close())

	old, err := mqueue.Open(name, options.Open)
	require.NoError(t, err, "name and messages survive the last close")
	test.Cleanup(t, old)
	require.NoError(t, mqueue.Unlink(name))

	missing, err := mqueue.Open(name, options.Open)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, missing)
	require.ErrorIs(t, mqueue.Unlink(name), test.ErrNotExist)

	replacement := newQueue(t, name, options)
	require.NoError(t, replacement.Send([]byte("new"), 1))
	buffer := make([]byte, options.Limits.MessageSize)
	requireMessage(t, old, buffer, "original", 5)
	requireMessage(t, replacement, buffer, "new", 1)
}

func TestNonblockingLimitsPreserveWholeMessages(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{
		Open: mqueue.OpenOptions{Blocking: mqueue.Nonblocking}, Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	buffer := make([]byte, 4)
	n, priority, err := queue.Receive(buffer)
	require.ErrorIs(t, err, test.ErrTryAgain, "empty queue")
	require.Zero(t, n)
	require.Zero(t, priority)
	require.ErrorIs(t, queue.Send([]byte("large"), 0), test.ErrMessageTooLarge)
	require.ErrorIs(t, queue.Send([]byte("data"), 32768), test.ErrInvalidArgument)

	require.NoError(t, queue.Send([]byte("data"), 7))
	require.ErrorIs(t, queue.Send(nil, 0), test.ErrTryAgain, "full queue")
	n, priority, err = queue.Receive(buffer[:3])
	require.ErrorIs(t, err, test.ErrMessageTooLarge, "receive must require room for a complete message")
	require.Zero(t, n)
	require.Zero(t, priority)
	requireMessage(t, queue, buffer, "data", 7)
}

func TestBlockingModeBelongsToEachOpenDescription(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	queue := newQueue(t, name, mqueue.CreateOptions{Permissions: 0o600})
	other, err := mqueue.Open(name, mqueue.OpenOptions{})
	require.NoError(t, err)
	test.Cleanup(t, other)

	before, err := queue.Attributes()
	require.NoError(t, err)
	require.Positive(t, before.Limits.MaxMessages, "namespace supplies the default capacity")
	require.Positive(t, before.Limits.MessageSize, "namespace supplies the default message size")
	require.False(t, before.Nonblocking)

	previous, err := queue.SetBlocking(mqueue.Nonblocking)
	require.NoError(t, err)
	require.Equal(t, before, previous)
	after, err := queue.Attributes()
	require.NoError(t, err)
	require.True(t, after.Nonblocking)
	_, _, err = queue.Receive(make([]byte, after.Limits.MessageSize))
	require.ErrorIs(t, err, test.ErrTryAgain)
	independent, err := other.Attributes()
	require.NoError(t, err)
	require.Equal(t, before, independent)

	previous, err = queue.SetBlocking(mqueue.Blocking)
	require.NoError(t, err)
	require.Equal(t, after, previous)
	after, err = queue.Attributes()
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestQueuePermissionsAndHandleAccess(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	test.IPCUmask(t, 0o277)
	name := queueName()
	options := mqueue.CreateOptions{
		Open:   mqueue.OpenOptions{Access: mqueue.WriteOnly, Blocking: mqueue.Nonblocking},
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	}
	writer := newQueue(t, name, options)
	denied, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.WriteOnly})
	require.ErrorIs(t, err, test.ErrPermissionDenied, "umask removed owner write permission")
	require.Nil(t, denied)

	reader, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.ReadOnly, Blocking: mqueue.Nonblocking})
	require.NoError(t, err)
	test.Cleanup(t, reader)
	buffer := make([]byte, options.Limits.MessageSize)
	_, _, err = writer.Receive(buffer)
	require.ErrorIs(t, err, test.ErrBadDescriptor)
	require.ErrorIs(t, reader.Send(nil, 0), test.ErrBadDescriptor)
	require.NoError(t, writer.Send([]byte("yes"), 1), "the original write-only owner remains usable")
	requireMessage(t, reader, buffer, "yes", 1)
}

func TestExclusiveCreateAndRejectedLimitsLeaveQueuesIntact(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	options := mqueue.CreateOptions{
		Open: mqueue.OpenOptions{Blocking: mqueue.Nonblocking}, Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	}
	queue := newQueue(t, name, options)
	require.NoError(t, queue.Send([]byte("old"), 2))
	before := test.Descriptors(t)

	duplicate, err := mqueue.New(name, options)
	require.ErrorIs(t, err, test.ErrExists)
	require.Nil(t, duplicate)
	requireMessage(t, queue, make([]byte, options.Limits.MessageSize), "old", 2)

	invalid := queueName()
	options.Limits.MaxMessages = math.MaxInt
	rejected, err := mqueue.New(invalid, options)
	require.ErrorIs(t, err, test.ErrInvalidArgument, "the kernel enforces queue capacity limits")
	require.Nil(t, rejected)
	require.ErrorIs(t, mqueue.Unlink(invalid), test.ErrNotExist, "rejected creation left no name")
	require.Equal(t, before, test.Descriptors(t), "failed creation left no descriptor")
}

func sendMessages(t *testing.T, name, namespace string) {
	t.Helper()
	test.RecordChildCoverage(t)
	require.Equal(t, namespace, test.IPCNamespaceID(t), "producer shares the receiver's IPC namespace")
	producer, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.WriteOnly, Blocking: mqueue.Nonblocking})
	require.NoError(t, err)
	test.Cleanup(t, producer)

	require.NoError(t, producer.Send([]byte("routine"), 0))
	require.NoError(t, producer.Send([]byte("urgent-1"), 32767))
	require.NoError(t, producer.Send(nil, 7))
	require.NoError(t, producer.Send([]byte("urgent-2"), 32767))
}

func requireMessage(t *testing.T, queue *mqueue.Queue, buffer []byte, message string, priority mqueue.Priority) {
	t.Helper()
	n, receivedPriority, err := queue.Receive(buffer)
	require.NoError(t, err)
	require.Equal(t, len(message), n, "receive reports the complete message length")
	require.Equal(t, message, string(buffer[:n]))
	require.Equal(t, priority, receivedPriority)
}

func newQueue(t *testing.T, name string, options mqueue.CreateOptions) *mqueue.Queue {
	t.Helper()
	queue, err := mqueue.New(name, options)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := mqueue.Unlink(name); !errors.Is(err, os.ErrNotExist) {
			require.NoError(t, err)
		}
	})
	test.Cleanup(t, queue)
	return queue
}

func queueName() string {
	return "/go-linux-" + rand.Text()
}
