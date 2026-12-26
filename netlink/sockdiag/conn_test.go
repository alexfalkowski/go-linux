//go:build linux

package sockdiag_test

import (
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/sockdiag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenWithDeadlineRejectsInvalidOptions(t *testing.T) {
	conn, err := sockdiag.OpenWithDeadline(netlink.Options{DatagramSize: 1}, time.Time{})
	test.NoResource(t, conn, err, os.ErrInvalid)
}

func TestExpiredInitialDeadlineStopsTheFirstQuery(t *testing.T) {
	deadline := time.Now().Add(-time.Second)
	conn, err := sockdiag.OpenWithDeadline(netlink.Options{}, deadline)
	require.NoError(t, err)
	test.Cleanup(t, conn)

	rows, err := conn.TCP(sockdiag.IPv4, sockdiag.Listen)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	require.Nil(t, rows)
}

func TestTCPStateFilters(t *testing.T) {
	verifyBothTCPFamilies(t)
}

func verifyBothTCPFamilies(t *testing.T) {
	t.Helper()
	t.Run("IPv4", func(t *testing.T) {
		verifyTCPStateFilters(t, sockdiag.IPv4, "tcp4", netip.MustParseAddr("127.0.0.1"), netip.IPv4Unspecified())
	})
	t.Run("IPv6", func(t *testing.T) {
		verifyTCPStateFilters(t, sockdiag.IPv6, "tcp6", netip.IPv6Loopback(), netip.IPv6Unspecified())
	})
}

func TestTCPResponseLimitClosesIncompleteConnection(t *testing.T) {
	listenTCP(t, "tcp4", netip.MustParseAddr("127.0.0.1"))
	conn, err := sockdiag.Open(netlink.Options{MaxResponseBytes: 16})
	require.NoError(t, err)
	test.Cleanup(t, conn)
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))

	rows, err := conn.TCP(sockdiag.IPv4, sockdiag.Listen)
	require.ErrorIs(t, err, netlink.ErrLimit)
	require.Nil(t, rows)
	rows, err = conn.TCP(sockdiag.IPv4, sockdiag.Listen)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Nil(t, rows)
}

func TestDiagnosticsConnectionOwnership(t *testing.T) {
	var zero sockdiag.Conn
	rows, err := zero.TCP(sockdiag.IPv4)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, rows)
	require.ErrorIs(t, zero.Close(), os.ErrInvalid)
	require.ErrorIs(t, zero.SetDeadline(time.Time{}), os.ErrInvalid)

	conn := diagnostics(t)
	rows, err = conn.TCP(sockdiag.Family(255))
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, rows)
	rows, err = conn.TCP(sockdiag.IPv4, sockdiag.State(255))
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, rows)
	_, err = conn.TCP(sockdiag.IPv4, sockdiag.Listen)
	require.NoError(t, err, "the owner remains usable after rejecting input")

	require.NoError(t, conn.Close())
	require.ErrorIs(t, conn.Close(), os.ErrClosed)
	require.ErrorIs(t, conn.SetDeadline(time.Now()), os.ErrClosed)
	rows, err = conn.TCP(sockdiag.IPv4)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Nil(t, rows)
}

func verifyTCPStateFilters(t *testing.T, family sockdiag.Family, network string, loopback, unspecified netip.Addr) {
	t.Helper()

	listener := listenTCP(t, network, loopback)
	serverAddress := listener.Addr().(*net.TCPAddr).AddrPort()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	client, err := dialer.DialContext(t.Context(), network, serverAddress.String())
	require.NoError(t, err)
	test.Cleanup(t, client)
	clientAddress := client.LocalAddr().(*net.TCPAddr).AddrPort()
	conn := diagnostics(t)

	var serverListener sockdiag.TCPSocket
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		listeners, err := conn.TCP(family, sockdiag.Listen)
		require.NoError(collect, err)
		serverListener = socketAt(collect, listeners, serverAddress, netip.AddrPortFrom(unspecified, 0))
		require.Equal(collect, sockdiag.Listen, serverListener.State)
		require.Equal(collect, uint32(1), serverListener.ReceiveQueue, "one connection awaits accept")
		require.Positive(collect, serverListener.SendQueue, "the listener reports its configured backlog")
	}, time.Second, 10*time.Millisecond)

	accepted, err := listener.AcceptTCP()
	require.NoError(t, err)
	test.Cleanup(t, accepted)

	established, err := conn.TCP(family, sockdiag.Established)
	require.NoError(t, err)
	require.Nil(t, findSocket(established, serverAddress, serverListener.Remote), "the established filter must exclude the listener")
	require.Contains(t, established, sockdiag.TCPSocket{Local: serverAddress, Remote: clientAddress, State: sockdiag.Established})
	require.Contains(t, established, sockdiag.TCPSocket{Local: clientAddress, Remote: serverAddress, State: sockdiag.Established})

	listeners, err := conn.TCP(family, sockdiag.Listen)
	require.NoError(t, err)
	require.Nil(t, findSocket(listeners, serverAddress, clientAddress), "the listen filter must exclude the accepted socket")
	require.Nil(t, findSocket(listeners, clientAddress, serverAddress), "the listen filter must exclude the client socket")
	drained := socketAt(t, listeners, serverAddress, serverListener.Remote)
	require.Equal(t, sockdiag.Listen, drained.State)
	require.Zero(t, drained.ReceiveQueue, "accept drains the listener receive queue")
	require.Equal(t, serverListener.SendQueue, drained.SendQueue, "the configured backlog remains constant")

	both, err := conn.TCP(family, sockdiag.Listen, sockdiag.Established)
	require.NoError(t, err)
	require.Contains(t, both, drained)
	require.Contains(t, both, sockdiag.TCPSocket{Local: serverAddress, Remote: clientAddress, State: sockdiag.Established})

	all, err := conn.TCP(family)
	require.NoError(t, err)
	require.Contains(t, all, drained)
	require.Contains(t, all, sockdiag.TCPSocket{Local: serverAddress, Remote: clientAddress, State: sockdiag.Established})

	require.NoError(t, client.SetWriteDeadline(time.Now().Add(5*time.Second)))
	const payload = "queued TCP data"
	_, err = client.Write([]byte(payload))
	require.NoError(t, err)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		sockets, err := conn.TCP(family, sockdiag.Established)
		require.NoError(collect, err)
		server := socketAt(collect, sockets, serverAddress, clientAddress)
		require.Equal(collect, uint32(len(payload)), server.ReceiveQueue, "the accepted socket reports unread bytes")
	}, time.Second, 10*time.Millisecond)
}

func socketAt(t require.TestingT, sockets []sockdiag.TCPSocket, local, remote netip.AddrPort) sockdiag.TCPSocket {
	entry := findSocket(sockets, local, remote)
	require.NotNilf(t, entry, "missing TCP socket with local %s, remote %s", local, remote)
	return *entry
}

func findSocket(sockets []sockdiag.TCPSocket, local, remote netip.AddrPort) *sockdiag.TCPSocket {
	for i := range sockets {
		entry := &sockets[i]
		if entry.Local == local && entry.Remote == remote {
			return entry
		}
	}
	return nil
}

func listenTCP(t *testing.T, network string, address netip.Addr) *net.TCPListener {
	t.Helper()
	listener, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(netip.AddrPortFrom(address, 0)))
	require.NoError(t, err)
	test.Cleanup(t, listener)
	require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))
	return listener
}

func diagnostics(t *testing.T) *sockdiag.Conn {
	t.Helper()
	conn, err := sockdiag.Open(netlink.Options{})
	require.NoError(t, err)
	test.Cleanup(t, conn)
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	return conn
}
