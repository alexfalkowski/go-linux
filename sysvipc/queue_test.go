//go:build linux

package sysvipc_test

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"strconv"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/sysvipc"
	"github.com/stretchr/testify/require"
)

func TestSelectMessagesFromAnIndependentProducer(t *testing.T) {
	const key sysvipc.Key = -8602
	args := os.Args
	if len(args) >= 3 && args[len(args)-3] == "system-v-producer" {
		sendFixtureMessages(t, key, args[len(args)-2], args[len(args)-1])
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, key)
	ctx, command := test.Command(t, t.Name(), "-test.v", "--", "system-v-producer", strconv.FormatInt(int64(queue.ID()), 10), test.IPCNamespaceID(t))
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "producer exceeded its time bound")
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: "+t.Name()+" (")

	stat, err := queue.Stat()
	require.NoError(t, err)
	require.Equal(t, uint64(7), stat.Messages)
	require.EqualValues(t, command.Process.Pid, stat.LastSendPID)
	require.False(t, stat.LastSend.IsZero())
	require.True(t, stat.LastReceive.IsZero())

	requireMessage(t, queue, sysvipc.MessageSelector{Mode: sysvipc.ExactType, Type: 4}, "four", 4)
	requireMessage(t, queue, sysvipc.MessageSelector{Mode: sysvipc.LowestTypeAtMost, Type: 5}, "two", 2)
	requireMessage(t, queue, sysvipc.MessageSelector{Mode: sysvipc.ExceptType, Type: 7}, "later-four", 4)
	requireMessage(t, queue, sysvipc.MessageSelector{}, "seven", 7)
	requireMessage(t, queue, sysvipc.MessageSelector{Mode: sysvipc.ExactType, Type: math.MaxInt64}, "native", math.MaxInt64)
	requireMessage(t, queue, sysvipc.MessageSelector{Mode: sysvipc.LowestTypeAtMost, Type: math.MaxInt64 - 1}, "", 3)

	count, messageType, err := queue.Receive(nil, sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking})
	require.NoError(t, err)
	require.Zero(t, count)
	require.Equal(t, sysvipc.MessageType(math.MaxInt64-1), messageType)

	stat, err = queue.Stat()
	require.NoError(t, err)
	require.Zero(t, stat.Messages)
	require.Zero(t, stat.Bytes)
	require.False(t, stat.LastReceive.IsZero())
	require.EqualValues(t, os.Getpid(), stat.LastReceivePID)
}

func TestNonblockingAndTruncationPreserveKernelBehavior(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, sysvipc.Private)
	stat, err := queue.Stat()
	require.NoError(t, err)
	settings := stat.Settings
	settings.MaxBytes = 4
	require.NoError(t, queue.Set(settings))

	options := sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking}
	buffer := []byte("---")
	count, messageType, err := queue.Receive(buffer, options)
	require.ErrorIs(t, err, test.ErrNoMessage)
	require.Zero(t, count)
	require.Zero(t, messageType)

	require.NoError(t, queue.Send([]byte("data"), 1, sysvipc.Nonblocking))
	require.ErrorIs(t, queue.Send([]byte("x"), 2, sysvipc.Nonblocking), test.ErrTryAgain)

	missing := options
	missing.Select = sysvipc.MessageSelector{Mode: sysvipc.ExactType, Type: 2}
	_, _, err = queue.Receive(buffer, missing)
	require.ErrorIs(t, err, test.ErrNoMessage, "another type does not satisfy an exact selection")
	count, messageType, err = queue.Receive(buffer, options)
	require.ErrorIs(t, err, test.ErrArgumentListTooLong)
	require.Zero(t, count)
	require.Zero(t, messageType)
	require.Equal(t, "---", string(buffer))

	stat, err = queue.Stat()
	require.NoError(t, err)
	require.Equal(t, uint64(1), stat.Messages)
	require.Equal(t, uint64(4), stat.Bytes)
	options.Truncation = sysvipc.TruncateMessage
	count, messageType, err = queue.Receive(buffer, options)
	require.NoError(t, err)
	require.Equal(t, 3, count)
	require.Equal(t, sysvipc.MessageType(1), messageType)
	require.Equal(t, "dat", string(buffer))
	_, _, err = queue.Receive(buffer, options)
	require.ErrorIs(t, err, test.ErrNoMessage, "truncation consumes the entire message")
}

func TestSendRejectsOversizedMessages(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, sysvipc.Private)
	oversized := make([]byte, test.SystemVMessageLimit(t)+1)
	require.ErrorIs(t, queue.Send(oversized, 1, sysvipc.Nonblocking), test.ErrInvalidArgument)

	// Reserve address space only. Send must reject this length before reading the payload.
	unreadable := test.Anonymous(t, math.MaxInt32+1, mmap.Options{Protection: mmap.NoAccess})
	require.ErrorIs(t, queue.Send(unreadable.Bytes(), 1, sysvipc.Nonblocking), test.ErrInvalidArgument)
	stat, err := queue.Stat()
	require.NoError(t, err)
	require.Zero(t, stat.Messages)
}

func TestQueueLimitAlsoCountsEmptyMessages(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, sysvipc.Private)
	stat, err := queue.Stat()
	require.NoError(t, err)
	settings := stat.Settings
	settings.MaxBytes = 1
	require.NoError(t, queue.Set(settings))
	require.NoError(t, queue.Send(nil, 5, sysvipc.Nonblocking))
	require.ErrorIs(t, queue.Send(nil, 6, sysvipc.Nonblocking), test.ErrTryAgain)

	stat, err = queue.Stat()
	require.NoError(t, err)
	require.Equal(t, uint64(1), stat.Messages)
	require.Zero(t, stat.Bytes)
	count, messageType, err := queue.Receive(nil, sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking})
	require.NoError(t, err)
	require.Zero(t, count)
	require.Equal(t, sysvipc.MessageType(5), messageType)
	require.NoError(t, queue.Send(nil, 6, sysvipc.Nonblocking))
}

func TestRejectsInvalidQueueInputWithoutSideEffects(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	invalid, err := sysvipc.NewQueue(1, fs.ModeSetuid|0o600)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	invalid, err = sysvipc.OpenQueue(sysvipc.Private)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	invalid, err = sysvipc.QueueFromID(-1)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	require.Empty(t, test.SystemVQueueIDs(t))

	zero := new(sysvipc.Queue)
	require.Equal(t, sysvipc.QueueID(-1), zero.ID())
	require.ErrorIs(t, zero.Remove(), os.ErrInvalid)
	count, messageType, err := zero.Receive(nil, sysvipc.ReceiveOptions{})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, count)
	require.Zero(t, messageType)
	address, err := sysvipc.QueueFromID(0)
	require.NoError(t, err)
	require.Zero(t, address.ID(), "zero is a valid numeric Linux ID")

	queue := newQueue(t, sysvipc.Private)
	require.ErrorIs(t, queue.Send(nil, 0, sysvipc.Nonblocking), os.ErrInvalid)
	require.ErrorIs(t, queue.Send(nil, -1, sysvipc.Nonblocking), os.ErrInvalid)
	require.ErrorIs(t, queue.Send(nil, 1, sysvipc.WaitMode(255)), os.ErrInvalid)
	require.NoError(t, queue.Send([]byte("payload"), 1, sysvipc.Nonblocking))

	buffer := make([]byte, 16)
	for _, selector := range []sysvipc.MessageSelector{
		{Mode: sysvipc.FirstMessage, Type: 1},
		{Mode: sysvipc.ExactType},
		{Mode: sysvipc.LowestTypeAtMost, Type: -1},
		{Mode: sysvipc.SelectionMode(255), Type: 1},
	} {
		_, _, err := queue.Receive(buffer, sysvipc.ReceiveOptions{Select: selector, Wait: sysvipc.Nonblocking})
		require.ErrorIs(t, err, os.ErrInvalid)
	}
	_, _, err = queue.Receive(buffer, sysvipc.ReceiveOptions{Wait: sysvipc.WaitMode(255)})
	require.ErrorIs(t, err, os.ErrInvalid)
	_, _, err = queue.Receive(buffer, sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking, Truncation: sysvipc.TruncationMode(255)})
	require.ErrorIs(t, err, os.ErrInvalid)
	requireMessage(t, queue, sysvipc.MessageSelector{}, "payload", 1)
	_, _, err = queue.Receive(buffer, sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking})
	require.ErrorIs(t, err, test.ErrNoMessage)
}

func newQueue(t *testing.T, key sysvipc.Key) *sysvipc.Queue {
	t.Helper()
	queue, err := sysvipc.NewQueue(key, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() {
		err := queue.Remove()
		if !errors.Is(err, test.ErrInvalidArgument) {
			require.NoError(t, err)
		}
	})
	return queue
}

func sendFixtureMessages(t *testing.T, key sysvipc.Key, peerID, namespace string) {
	t.Helper()
	test.RecordChildCoverage(t)
	require.Equal(t, namespace, test.IPCNamespaceID(t))
	id, err := strconv.ParseInt(peerID, 10, 32)
	require.NoError(t, err)
	queue, err := sysvipc.QueueFromID(sysvipc.QueueID(id))
	require.NoError(t, err)
	byKey, err := sysvipc.OpenQueue(key)
	require.NoError(t, err)
	require.Equal(t, queue.ID(), byKey.ID())

	require.NoError(t, queue.Send([]byte("seven"), 7, sysvipc.Nonblocking))
	require.NoError(t, queue.Send([]byte("four"), 4, sysvipc.Nonblocking))
	require.NoError(t, queue.Send([]byte("two"), 2, sysvipc.Nonblocking))
	require.NoError(t, queue.Send([]byte("later-four"), 4, sysvipc.Nonblocking))
	test.SendSystemVMessage(t, int32(queue.ID()), math.MaxInt64, "native")
	require.NoError(t, queue.Send(nil, math.MaxInt64-1, sysvipc.Nonblocking))
	require.NoError(t, queue.Send(nil, 3, sysvipc.Nonblocking))
}

func requireMessage(t *testing.T, queue *sysvipc.Queue, selector sysvipc.MessageSelector, payload string, wantType sysvipc.MessageType) {
	t.Helper()
	buffer := make([]byte, 32)
	count, messageType, err := queue.Receive(buffer, sysvipc.ReceiveOptions{Select: selector, Wait: sysvipc.Nonblocking})
	require.NoError(t, err)
	require.Equal(t, payload, string(buffer[:count]))
	require.Equal(t, wantType, messageType)
}
