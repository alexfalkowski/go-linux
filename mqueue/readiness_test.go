//go:build linux

package mqueue_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/epoll"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mqueue"
	"github.com/stretchr/testify/require"
)

func TestQueueReadinessTracksCapacityAndSurvivesClose(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	name := queueName()
	queue := newQueue(t, name, mqueue.CreateOptions{
		Open:   mqueue.OpenOptions{Access: mqueue.ReadOnly},
		Limits: mqueue.Limits{MaxMessages: 1, MessageSize: 4}, Permissions: 0o600,
	})
	peer, err := mqueue.Open(name, mqueue.OpenOptions{Blocking: mqueue.Nonblocking})
	require.NoError(t, err)
	test.Cleanup(t, peer)
	poller, err := epoll.New()
	require.NoError(t, err)
	test.Cleanup(t, poller)
	registration, err := queue.Register(poller, epoll.Readable|epoll.Writable)
	require.NoError(t, err)
	test.Cleanup(t, registration)

	events := make([]epoll.Event, 1)
	n, err := poller.Wait(events, 0)
	require.NoError(t, err)
	require.Equal(t, []epoll.Event{{Registration: registration, Events: epoll.Writable}}, events[:n])
	attrib, err := queue.Attributes()
	require.NoError(t, err)
	require.False(t, attrib.Nonblocking, "registration preserves kernel blocking mode")

	require.NoError(t, peer.Send([]byte("work"), 8))
	require.NoError(t, queue.Close())
	require.NoError(t, mqueue.Unlink(name))
	closed, err := queue.Register(poller, epoll.Readable)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Nil(t, closed)
	n, err = poller.Wait(events, 0)
	require.NoError(t, err)
	require.Equal(t, []epoll.Event{{Registration: registration, Events: epoll.Readable}}, events[:n])
	requireMessage(t, peer, make([]byte, 4), "work", 8)

	n, err = poller.Wait(events, 0)
	require.NoError(t, err)
	require.Equal(t, []epoll.Event{{Registration: registration, Events: epoll.Writable}}, events[:n])
	require.NoError(t, registration.Close())
	require.NoError(t, peer.Send(nil, 0), "registration close leaves other owners usable")
}

func TestNonblockingQueueHoldsOnlyItsExplicitEpollWatch(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, queueName(), mqueue.CreateOptions{
		Open: mqueue.OpenOptions{Blocking: mqueue.Nonblocking}, Permissions: 0o600,
	})
	poller := test.Poller(t)
	before := test.EpollWatchCount(t)

	rejected, err := queue.Register(poller, 1<<26)
	test.NoResource(t, rejected, err, os.ErrInvalid)
	require.Equal(t, before, test.EpollWatchCount(t), "rejection must leave no watch on the queue")

	registration, err := queue.Register(poller, epoll.Readable)
	require.NoError(t, err)
	test.Cleanup(t, registration)
	require.Equal(t, before+1, test.EpollWatchCount(t), "only the explicit poller watches the queue")
	require.NoError(t, registration.Close())
	require.Equal(t, before, test.EpollWatchCount(t), "closing the registration releases its watch while the queue stays open")
}
