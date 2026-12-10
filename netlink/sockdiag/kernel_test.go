//go:build linux

package sockdiag_test

import (
	"net"
	"net/netip"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/alexfalkowski/go-linux/v7/netlink/sockdiag"
	"github.com/stretchr/testify/require"
)

func TestTCPStateFiltersInPrivateNetworkNamespace(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	test.BringLoopbackUp(t)
	verifyBothTCPFamilies(t)
}

func TestDiagnosticsConnectionRetainsOpeningNetworkNamespace(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	test.BringLoopbackUp(t)
	firstListener := listenTCP(t, "tcp4", netip.MustParseAddr("127.0.0.1"))
	firstAddress := firstListener.Addr().(*net.TCPAddr).AddrPort()
	first := diagnostics(t)
	remote := netip.AddrPortFrom(netip.IPv4Unspecified(), 0)
	before, err := first.TCP(sockdiag.IPv4, sockdiag.Listen)
	require.NoError(t, err)
	firstSocket := socketAt(t, before, firstAddress, remote)

	child, input := test.NamespaceChild(t, namespace.Network)
	target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
	test.InNetworkNamespace(t, target, func() {
		test.BringLoopbackUp(t)
		secondListener := listenTCP(t, "tcp4", netip.MustParseAddr("127.0.0.2"))
		secondAddress := secondListener.Addr().(*net.TCPAddr).AddrPort()
		second := diagnostics(t)
		sockets, err := second.TCP(sockdiag.IPv4, sockdiag.Listen)
		require.NoError(t, err)
		require.Len(t, sockets, 1, "the new namespace contains only its fixture listener")
		secondSocket := socketAt(t, sockets, secondAddress, remote)

		sockets, err = first.TCP(sockdiag.IPv4, sockdiag.Listen)
		require.NoError(t, err)
		require.Equal(t, []sockdiag.TCPSocket{firstSocket}, sockets)
		require.NotContains(t, sockets, secondSocket)
	})
	require.NoError(t, input.Close())
	require.NoError(t, child.Wait())
}

func TestNamespaceWaitingChild(t *testing.T) {
	test.NamespaceWaitingChild(t)
}
