//go:build linux

package test

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/stretchr/testify/require"
)

// InNetworkNamespace runs a fixture on a dedicated thread in target. The
// surrounding test must already run in a private network namespace child.
func InNetworkNamespace(t *testing.T, target *namespace.Handle, operation func()) {
	t.Helper()
	LockedThread(t, func() {
		require.NoError(t, target.Enter())
		operation()
	})
}

// InterfaceNames independently lists the kernel interface names visible through net.
func InterfaceNames(t *testing.T) []string {
	t.Helper()
	interfaces, err := net.Interfaces()
	require.NoError(t, err)
	names := make([]string, 0, len(interfaces))
	for _, iface := range interfaces {
		names = append(names, iface.Name)
	}
	return names
}

// ListenUDP binds a test-owned IPv4 address and bounds its I/O.
func ListenUDP(tb testing.TB, address netip.Addr) *net.UDPConn {
	tb.Helper()
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(address, 0)))
	require.NoError(tb, err)
	Cleanup(tb, conn)
	require.NoError(tb, conn.SetDeadline(time.Now().Add(5*time.Second)))
	return conn
}

// Route opens a typed routing connection with cleanup and bounded request I/O.
func Route(t *testing.T) *route.Conn {
	t.Helper()
	conn, err := route.Open(netlink.Options{Validation: netlink.StrictValidation})
	require.NoError(t, err)
	Cleanup(t, conn)
	require.NoError(t, conn.SetDeadline(time.Now().Add(5*time.Second)))
	return conn
}

// RouteListener joins selected typed groups with cleanup and bounded reading.
func RouteListener(t *testing.T, groups ...route.Group) *route.Listener {
	t.Helper()
	listener, err := route.Listen(netlink.Options{}, groups...)
	require.NoError(t, err)
	Cleanup(t, listener)
	require.NoError(t, listener.SetReadDeadline(time.Now().Add(5*time.Second)))
	return listener
}

// RouteEvent consumes notifications until the scenario's predicate matches.
// Unmatched events and the rest of the matching datagram are discarded; the
// listener's deadline bounds the wait. Use before triggering the next mutation.
func RouteEvent(t *testing.T, listener *route.Listener, matches func(route.Event) bool) route.Event {
	t.Helper()
	for {
		events, err := listener.ReadEvents()
		require.NoError(t, err)
		for _, event := range events {
			if matches(event) {
				return event
			}
		}
	}
}

// RouteLink observes an existing named interface using typed route listing.
func RouteLink(t *testing.T, conn *route.Conn, name string) route.Link {
	t.Helper()
	links, err := conn.Links()
	require.NoError(t, err)
	for _, link := range links {
		if link.Name == name {
			return link
		}
	}
	require.FailNow(t, "interface missing", name)
	return route.Link{}
}

// RouteDummy creates an active dummy interface in the test's private network namespace.
func RouteDummy(t *testing.T, conn *route.Conn, name string) int {
	t.Helper()
	require.NoError(t, conn.AddLink(name, route.Dummy))
	index := RouteLink(t, conn, name).Index
	require.NoError(t, conn.ChangeLink(index, route.LinkChange{Flags: route.Up, Change: route.Up}))
	return index
}

// RouteAddress observes an address identified by its interface and prefix.
// Other configuration fields remain for the scenario's behavioral assertions.
func RouteAddress(t *testing.T, conn *route.Conn, family route.Family, config route.AddressConfig) route.Address {
	t.Helper()
	addresses, err := conn.Addresses(family)
	require.NoError(t, err)
	for _, address := range addresses {
		if address.Index == config.Index && address.Prefix == config.Prefix {
			return address
		}
	}
	require.FailNow(t, "address missing", config.Prefix)
	return route.Address{}
}
