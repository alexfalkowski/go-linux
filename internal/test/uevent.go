//go:build linux

package test

import (
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/socket"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// UeventDatagram encodes the header and properties of one native kernel uevent.
func UeventDatagram(header string, properties ...string) []byte {
	return []byte(header + "\x00" + strings.Join(properties, "\x00") + "\x00")
}

// SendUeventUnicast sends a test datagram directly to a listener owned by the
// test. The kernel reports the actual userspace sender, independent of payload.
func SendUeventUnicast(t *testing.T, receiver int, data []byte) {
	t.Helper()
	sender := NetlinkSocket(t, unix.NETLINK_KOBJECT_UEVENT)
	address := socket.NetlinkAddress{PortID: NetlinkAddress(t, receiver).PortID}
	n, err := sender.Send(data, address)
	require.NoError(t, err)
	require.Len(t, data, n)
}

// SendUeventMulticastProbe sends a single marker byte to group 1 in the
// fixture's private network namespace to exercise sender rejection before decoding.
func SendUeventMulticastProbe(t *testing.T) {
	t.Helper()
	sender := NetlinkSocket(t, unix.NETLINK_KOBJECT_UEVENT)
	n, err := sender.Send([]byte{0}, socket.NetlinkAddress{Groups: 1})
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

// LimitUeventQueue reduces the capacity of a test-owned socket so the fixture
// can induce kernel-reported loss without changing host settings.
func LimitUeventQueue(t *testing.T, receiver int) {
	t.Helper()
	require.NoError(t, unix.SetsockoptInt(receiver, unix.SOL_SOCKET, unix.SO_RCVBUF, 1024))
}
