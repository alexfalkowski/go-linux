//go:build linux

package mqueue_test

import (
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mqueue"
	"github.com/stretchr/testify/require"
)

func TestTimedOperationsUseNativeRealtimeTimeout(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	buffer := make([]byte, 4)
	beforeEpoch := time.Unix(-1, 0)
	require.ErrorIs(t, queue.SendTimed(nil, 0, beforeEpoch), test.ErrInvalidArgument)
	_, _, err := queue.ReceiveTimed(buffer, beforeEpoch)
	require.ErrorIs(t, err, test.ErrInvalidArgument)

	receiveTimeout := time.Now().Add(50 * time.Millisecond)
	n, priority, err := queue.ReceiveTimed(buffer, receiveTimeout)
	require.ErrorIs(t, err, test.ErrTimedOut, "native receive timeout")
	require.Zero(t, n)
	require.Zero(t, priority)
	require.GreaterOrEqual(t, time.Now().UnixNano(), receiveTimeout.UnixNano())

	expired := time.Unix(0, 0)
	require.NoError(t, queue.SendTimed([]byte("keep"), 7, expired), "an available slot needs no wait")
	sendTimeout := time.Now().Add(50 * time.Millisecond)
	require.ErrorIs(t, queue.SendTimed([]byte("drop"), 1, sendTimeout), test.ErrTimedOut, "native send timeout")
	require.GreaterOrEqual(t, time.Now().UnixNano(), sendTimeout.UnixNano())
	n, priority, err = queue.ReceiveTimed(buffer, expired)
	require.NoError(t, err, "an available message needs no wait")
	require.Equal(t, "keep", string(buffer[:n]))
	require.Equal(t, mqueue.Priority(7), priority)
	_, _, err = queue.ReceiveTimed(buffer, expired)
	require.ErrorIs(t, err, test.ErrTimedOut, "expired blocking receive")

	_, err = queue.SetBlocking(mqueue.Nonblocking)
	require.NoError(t, err)
	_, _, err = queue.ReceiveTimed(buffer, expired)
	require.ErrorIs(t, err, test.ErrTryAgain, "nonblocking mode takes precedence over timeout")
	require.NoError(t, queue.SendTimed(nil, 0, expired))
	require.ErrorIs(t, queue.SendTimed(nil, 0, expired), test.ErrTryAgain, "nonblocking send on a full queue")
}

func TestTimedSendSurvivesCloseAndUnlink(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	before := test.Descriptors(t)
	writer := newQueue(t, name, mqueue.CreateOptions{
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	fd := test.NewDescriptor(t, before)
	reader, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.ReadOnly, Blocking: mqueue.Nonblocking})
	require.NoError(t, err)
	test.Cleanup(t, reader)
	require.NoError(t, writer.Send([]byte("old"), 1))

	started := make(chan int, 1)
	pending := test.StartRead(t, func() (struct{}, error) {
		started <- test.LockThread()
		return struct{}{}, writer.SendTimed([]byte("new"), 9, time.Now().Add(5*time.Second))
	})
	test.WaitForQueueSend(t, test.Receive(t, started), fd)
	require.NoError(t, writer.Close())
	require.NoError(t, mqueue.Unlink(name))
	require.ErrorIs(t, writer.SendTimed(nil, 0, time.Now()), os.ErrClosed)
	require.NoError(t, test.DescriptorError(fd), "the admitted send retains its descriptor")

	buffer := make([]byte, 4)
	requireMessage(t, reader, buffer, "old", 1)
	require.NoError(t, test.Receive(t, pending).Err)
	requireMessage(t, reader, buffer, "new", 9)
	require.ErrorIs(t, test.DescriptorError(fd), test.ErrBadDescriptor, "the completed send releases its descriptor")
}
