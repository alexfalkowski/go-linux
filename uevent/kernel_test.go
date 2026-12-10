//go:build linux

package uevent_test

import (
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/alexfalkowski/go-linux/v7/uevent"
	"github.com/stretchr/testify/require"
)

func TestDeviceAddAndRemove(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	listener := listen(t, uevent.Options{})
	conn := test.Route(t)
	const name = "uevent-fixture"
	require.NoError(t, conn.AddLink(name, route.Dummy))
	link := test.RouteLink(t, conn, name)
	added := readLinkEvent(t, listener, name, uevent.Add)
	require.Equal(t, "net", added.Subsystem)
	require.Equal(t, "/devices/virtual/net/"+name, added.DevPath)
	require.NotEmpty(t, added.Properties["SEQNUM"])

	require.NoError(t, conn.DeleteLink(link.Index))
	removed := readLinkEvent(t, listener, name, uevent.Remove)
	require.Equal(t, "net", removed.Subsystem)
	require.Equal(t, added.DevPath, removed.DevPath)
	require.NotEmpty(t, removed.Properties["SEQNUM"])
	require.Equal(t, "add", added.Properties["ACTION"], "later reads must preserve earlier events")
}

func TestListenerRejectsUserspaceSender(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	before := test.Descriptors(t)
	listener := listen(t, uevent.Options{})
	fd := test.NewDescriptor(t, before)
	data := test.UeventDatagram("add@/devices/virtual/net/example", "ACTION=add", "DEVPATH=/devices/virtual/net/example", "SUBSYSTEM=net")
	test.SendUeventUnicast(t, fd, data)

	event, err := listener.ReadEvent()
	require.ErrorIs(t, err, uevent.ErrUnexpectedSender)
	require.Equal(t, uevent.Event{}, event)

	test.SendUeventMulticastProbe(t)
	event, err = listener.ReadEvent()
	require.ErrorIs(t, err, uevent.ErrUnexpectedSender, "group 1 still requires a kernel sender")
	require.Equal(t, uevent.Event{}, event)

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("example", route.Dummy))
	added := readLinkEvent(t, listener, "example", uevent.Add)
	require.Equal(t, "/devices/virtual/net/example", added.DevPath)
}

func TestListenerReportsTruncatedEvent(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	listener := listen(t, uevent.Options{DatagramSize: 1})
	conn := test.Route(t)
	require.NoError(t, conn.AddLink("truncated", route.Dummy))
	event, err := listener.ReadEvent()
	require.ErrorIs(t, err, uevent.ErrTruncated)
	require.Equal(t, uevent.Event{}, event)

	link := test.RouteLink(t, conn, "truncated")
	require.NoError(t, conn.DeleteLink(link.Index))
	event, err = listener.ReadEvent()
	require.ErrorIs(t, err, uevent.ErrTruncated, "truncation leaves the listener open")
	require.Equal(t, uevent.Event{}, event)
}

func TestListenerReportsReceiveQueueOverflow(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	before := test.Descriptors(t)
	listener := listen(t, uevent.Options{})
	test.LimitUeventQueue(t, test.NewDescriptor(t, before))
	conn := test.Route(t)
	for range 16 {
		require.NoError(t, conn.AddLink("overflow", route.Dummy))
		link := test.RouteLink(t, conn, "overflow")
		require.NoError(t, conn.DeleteLink(link.Index))
	}

	event, err := listener.ReadEvent()
	require.ErrorIs(t, err, test.ErrNoBufferSpace)
	require.Equal(t, uevent.Event{}, event)
	event, err = listener.ReadEvent()
	require.NoError(t, err, "queued events remain readable after overflow")
	const path = "/devices/virtual/net/overflow"
	deviceEvent := event.DevPath == path || strings.HasPrefix(event.DevPath, path+"/")
	require.True(t, deviceEvent, "queued event belongs to the test device: %s", event.DevPath)
}

func readLinkEvent(t *testing.T, listener *uevent.Listener, name string, action uevent.Action) uevent.Event {
	t.Helper()
	for {
		event, err := listener.ReadEvent()
		require.NoError(t, err, "waiting for %s on %s", action, name)
		if event.Properties["INTERFACE"] == name && event.Action == action {
			return event
		}
	}
}
