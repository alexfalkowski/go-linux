//go:build linux

package uevent_test

import (
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/uevent"
	"github.com/stretchr/testify/require"
)

func TestListenerInvalidAndClosed(t *testing.T) {
	for _, size := range []int{-1, (64 << 10) + 1} {
		listener, err := uevent.Listen(uevent.Options{DatagramSize: size})
		require.ErrorIs(t, err, os.ErrInvalid)
		require.Nil(t, listener)
	}

	var zero uevent.Listener
	event, err := zero.ReadEvent()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Equal(t, uevent.Event{}, event)
	require.ErrorIs(t, zero.SetReadDeadline(time.Time{}), os.ErrInvalid)
	require.ErrorIs(t, zero.Close(), os.ErrInvalid)

	before := test.Descriptors(t)
	listener, err := uevent.Listen(uevent.Options{})
	require.NoError(t, err)
	test.Cleanup(t, listener)
	fd := test.NewDescriptor(t, before)
	require.NoError(t, listener.Close())
	require.NotContains(t, test.Descriptors(t), fd, "closing releases the listener descriptor")

	event, err = listener.ReadEvent()
	require.ErrorIs(t, err, os.ErrClosed)
	require.Equal(t, uevent.Event{}, event)
	require.ErrorIs(t, listener.SetReadDeadline(time.Time{}), os.ErrClosed)
	require.ErrorIs(t, listener.Close(), os.ErrClosed)
}

func TestListenerInterruptsPendingRead(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	listener := listen(t, uevent.Options{})
	pending := test.StartRead(t, listener.ReadEvent)
	require.NoError(t, listener.SetReadDeadline(time.Now()))
	result := test.Receive(t, pending)
	require.ErrorIs(t, result.Err, os.ErrDeadlineExceeded)
	require.Equal(t, uevent.Event{}, result.Value)

	require.NoError(t, listener.SetReadDeadline(time.Time{}))
	pending = test.StartRead(t, listener.ReadEvent)
	require.NoError(t, listener.Close())
	result = test.Receive(t, pending)
	require.ErrorIs(t, result.Err, os.ErrClosed)
	require.Equal(t, uevent.Event{}, result.Value)
}

func listen(t *testing.T, options uevent.Options) *uevent.Listener {
	t.Helper()
	listener, err := uevent.Listen(options)
	require.NoError(t, err)
	test.Cleanup(t, listener)
	require.NoError(t, listener.SetReadDeadline(time.Now().Add(5*time.Second)))
	return listener
}
