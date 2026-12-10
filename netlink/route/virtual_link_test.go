//go:build linux

package route_test

import (
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/stretchr/testify/require"
)

func TestVirtualLinkMutationsRejectInvalidInputs(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())

	for _, config := range []route.VethConfig{
		{}, {Name: "fixture%d", PeerName: "peer"}, {Name: "fixture", PeerName: "bad/name"}, {Name: "same", PeerName: "same"},
	} {
		require.ErrorIs(t, conn.AddVeth(config), os.ErrInvalid, "%+v", config)
	}
	require.ErrorIs(t, conn.AddLink("bad/name", route.Bridge), os.ErrInvalid)
	require.ErrorIs(t, conn.SetLinkMaster(0, 2), os.ErrInvalid)
	require.ErrorIs(t, conn.SetLinkMaster(2, 0), os.ErrInvalid)
	require.ErrorIs(t, conn.SetLinkMaster(2, 2), os.ErrInvalid)
	require.ErrorIs(t, conn.ClearLinkMaster(-1), os.ErrInvalid)

	network := test.Namespace(t, namespace.Network)
	user := test.Namespace(t, namespace.User)

	require.ErrorIs(t, conn.MoveLink(0, network, route.LinkMove{}), os.ErrInvalid)
	require.ErrorIs(t, conn.MoveLink(2, nil, route.LinkMove{}), os.ErrInvalid)
	require.ErrorIs(t, conn.MoveLink(2, network, route.LinkMove{Name: "renamed%d"}), os.ErrInvalid)
	require.ErrorIs(t, conn.MoveLink(2, user, route.LinkMove{}), os.ErrInvalid)
}

func TestVirtualLinkMutationsRespectConnectionLifetime(t *testing.T) {
	network := test.Namespace(t, namespace.Network)
	veth := route.VethConfig{Name: "fixture", PeerName: "peer"}
	var zero route.Conn
	require.ErrorIs(t, zero.AddVeth(veth), os.ErrInvalid)
	require.ErrorIs(t, zero.AddVethWithPeerIn(veth, network), os.ErrInvalid)
	require.ErrorIs(t, zero.MoveLink(2, network, route.LinkMove{}), os.ErrInvalid)

	closed := test.Route(t)
	require.NoError(t, closed.Close())
	require.ErrorIs(t, closed.AddLink("fixture", route.Bridge), os.ErrClosed)
	require.ErrorIs(t, closed.AddVeth(veth), os.ErrClosed)
	require.ErrorIs(t, closed.AddVethWithPeerIn(veth, network), os.ErrClosed)
	require.ErrorIs(t, closed.SetLinkMaster(2, 3), os.ErrClosed)
	require.ErrorIs(t, closed.ClearLinkMaster(2), os.ErrClosed)
	require.ErrorIs(t, closed.MoveLink(2, network, route.LinkMove{}), os.ErrClosed)
}

func TestAddVethWithPeerInRejectsInvalidInputs(t *testing.T) {
	conn := test.Route(t)
	network := test.Namespace(t, namespace.Network)
	user := test.Namespace(t, namespace.User)
	closed := test.Namespace(t, namespace.Network)
	require.NoError(t, closed.Close())

	veth := route.VethConfig{Name: "fixture", PeerName: "peer"}
	require.ErrorIs(t, conn.AddVethWithPeerIn(veth, nil), os.ErrInvalid)
	require.ErrorIs(t, conn.AddVethWithPeerIn(veth, new(namespace.Handle)), os.ErrInvalid)
	require.ErrorIs(t, conn.AddVethWithPeerIn(veth, user), os.ErrInvalid)
	require.ErrorIs(t, conn.AddVethWithPeerIn(veth, closed), os.ErrClosed)

	require.NoError(t, conn.Close())
	for _, config := range []route.VethConfig{
		{}, {Name: "fixture%d", PeerName: "peer"}, {Name: "fixture", PeerName: "bad/name"},
	} {
		require.ErrorIs(t, conn.AddVethWithPeerIn(config, network), os.ErrInvalid, "%+v", config)
	}
}

func TestMoveLinkRequiresALiveNetworkNamespace(t *testing.T) {
	conn := test.Route(t)
	user := test.Namespace(t, namespace.User)
	closed := test.Namespace(t, namespace.Network)
	require.NoError(t, closed.Close())

	require.ErrorIs(t, conn.MoveLink(2, new(namespace.Handle), route.LinkMove{}), os.ErrInvalid)
	require.ErrorIs(t, conn.MoveLink(2, user, route.LinkMove{}), os.ErrInvalid)
	require.ErrorIs(t, conn.MoveLink(2, closed, route.LinkMove{}), os.ErrClosed)
}

func TestMoveLinkOnClosedConnectionWithExhaustedDescriptors(t *testing.T) {
	const mode = "move-link-descriptor-exhaustion"
	if os.Args[len(os.Args)-1] == mode {
		conn := test.Route(t)
		target := test.Namespace(t, namespace.Network)
		require.NoError(t, conn.Close())
		test.ExhaustDescriptors(t)

		require.ErrorIs(t, conn.MoveLink(2, target, route.LinkMove{}), os.ErrClosed)
		return
	}

	ctx, command := test.Command(t, t.Name(), mode)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "descriptor-exhaustion subprocess: %s", output)
}

func TestMoveLinkOnClosedConnectionWhenNamespaceTypeQueryIsDenied(t *testing.T) {
	const mode = "move-link-namespace-type-denied"
	if os.Args[len(os.Args)-1] == mode {
		conn := test.Route(t)
		network := test.Namespace(t, namespace.Network)
		user := test.Namespace(t, namespace.User)
		require.NoError(t, conn.Close())

		test.RefuseNamespaceTypeQuery(t)
		_, err := network.Type()
		require.ErrorIs(t, err, test.ErrOperationNotPermitted)

		require.ErrorIs(t, conn.MoveLink(2, network, route.LinkMove{}), os.ErrClosed)
		require.ErrorIs(t, conn.MoveLink(2, user, route.LinkMove{}), os.ErrInvalid)
		return
	}

	ctx, command := test.Command(t, t.Name(), mode)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "namespace type denial subprocess: %s", output)
}

func TestVethPeerNameConflictLeavesExistingLinkAndNoNewPair(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("occupied", route.Dummy))
	original := test.RouteLink(t, conn, "occupied")

	require.ErrorIs(t, conn.AddVeth(route.VethConfig{Name: "fixture", PeerName: "occupied"}), test.ErrExists)

	names := test.InterfaceNames(t)
	require.NotContains(t, names, "fixture")
	require.Equal(t, original.Index, test.RouteLink(t, conn, "occupied").Index)
}

func TestVethDestinationNameConflictLeavesExistingPair(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	child, _ := test.NamespaceChild(t, namespace.Network)
	target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
	conn := test.Route(t)
	require.NoError(t, conn.AddVethWithPeerIn(route.VethConfig{Name: "host0", PeerName: "eth0"}, target))
	host := test.RouteLink(t, conn, "host0")
	localNames := test.InterfaceNames(t)
	var (
		peerNames []string
		peerIndex int
	)
	test.InNetworkNamespace(t, target, func() {
		peer, err := net.InterfaceByName("eth0")
		require.NoError(t, err)
		peerIndex = peer.Index
		peerNames = test.InterfaceNames(t)
	})
	require.Positive(t, peerIndex)

	before := test.DescriptorCount(t)
	err := conn.AddVethWithPeerIn(route.VethConfig{Name: "host1", PeerName: "eth0"}, target)
	require.ErrorIs(t, err, test.ErrExists)
	var acknowledgement *netlink.Error
	require.ErrorAs(t, err, &acknowledgement)
	require.Equal(t, before, test.DescriptorCount(t), "a rejected request releases its duplicate")
	require.ElementsMatch(t, localNames, test.InterfaceNames(t), "a rejected request creates no local endpoint")
	require.Equal(t, host.Index, test.RouteLink(t, conn, "host0").Index, "the original local endpoint survives")
	test.InNetworkNamespace(t, target, func() {
		peer, err := net.InterfaceByName("eth0")
		require.NoError(t, err)
		require.Equal(t, peerIndex, peer.Index, "the original destination endpoint survives")
		require.ElementsMatch(t, peerNames, test.InterfaceNames(t), "a rejected request creates no destination endpoint")
	})
}

func TestBridgeMembershipCanBeClearedWithoutDeletingThePort(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("bridge0", route.Bridge))
	bridge := test.RouteLink(t, conn, "bridge0")
	require.Equal(t, "bridge", bridge.Kind)
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "port0", PeerName: "peer0"}))
	port := test.RouteLink(t, conn, "port0")

	require.NoError(t, conn.SetLinkMaster(port.Index, bridge.Index))
	require.Equal(t, bridge.Index, test.RouteLink(t, conn, "port0").MasterIndex)

	require.NoError(t, conn.ClearLinkMaster(port.Index))
	cleared := test.RouteLink(t, conn, "port0")
	require.Zero(t, cleared.MasterIndex)
	require.Equal(t, port.Index, cleared.Index)
}

func TestReplacingBridgeMasterCanDetachBeforeRejection(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("bridge0", route.Bridge))
	bridge := test.RouteLink(t, conn, "bridge0")
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "port0", PeerName: "peer0"}))
	port := test.RouteLink(t, conn, "port0")
	require.NoError(t, conn.SetLinkMaster(port.Index, bridge.Index))
	require.Equal(t, bridge.Index, test.RouteLink(t, conn, "port0").MasterIndex)

	const missingIndex = 1 << 30
	require.ErrorIs(t, conn.SetLinkMaster(port.Index, missingIndex), test.ErrInvalidArgument)
	require.Zero(t, test.RouteLink(t, conn, "port0").MasterIndex)
}

func TestDeletingBridgeDetachesItsVethPort(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("bridge0", route.Bridge))
	bridge := test.RouteLink(t, conn, "bridge0")
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "port0", PeerName: "peer0"}))
	port := test.RouteLink(t, conn, "port0")
	require.NoError(t, conn.SetLinkMaster(port.Index, bridge.Index))
	require.Equal(t, bridge.Index, test.RouteLink(t, conn, "port0").MasterIndex)

	require.NoError(t, conn.DeleteLink(bridge.Index))
	names := test.InterfaceNames(t)
	require.NotContains(t, names, "bridge0")
	require.Contains(t, names, "peer0")
	detached := test.RouteLink(t, conn, "port0")
	require.Equal(t, port.Index, detached.Index)
	require.Zero(t, detached.MasterIndex)
}

func TestBridgeForwardsTrafficToAMovedVethEndpoint(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	child, _ := test.NamespaceChild(t, namespace.Network)
	target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
	conn := test.Route(t)

	require.NoError(t, conn.AddLink("bridge0", route.Bridge))
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "port0", PeerName: "guest0"}))
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "port1", PeerName: "client0"}))
	bridge := test.RouteLink(t, conn, "bridge0")
	guest := test.RouteLink(t, conn, "guest0")
	for _, name := range []string{"port0", "port1"} {
		port := test.RouteLink(t, conn, name)
		require.NoError(t, conn.SetLinkMaster(port.Index, bridge.Index))
		require.Equal(t, bridge.Index, test.RouteLink(t, conn, name).MasterIndex)
		require.NoError(t, conn.ChangeLink(port.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
	}
	require.NoError(t, conn.ChangeLink(bridge.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))

	require.NoError(t, conn.MoveLink(guest.Index, target, route.LinkMove{Name: "eth0"}))
	require.NotContains(t, test.InterfaceNames(t), "guest0", "the original interface left the connection's namespace")

	guestIP := netip.MustParsePrefix("192.0.2.20/24")
	var receiver *net.UDPConn
	test.InNetworkNamespace(t, target, func() {
		guestConn := test.Route(t)
		observed, err := net.InterfaceByName("eth0")
		require.NoError(t, err, "the renamed endpoint appears in the target namespace")
		require.Equal(t, "veth", test.RouteLink(t, guestConn, "eth0").Kind)
		require.NoError(t, guestConn.ChangeLink(observed.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
		require.NoError(t, guestConn.AddAddress(route.AddressConfig{Index: observed.Index, Prefix: guestIP}))
		receiver = test.ListenUDP(t, guestIP.Addr())
	})
	require.NotNil(t, receiver)
	client := test.RouteLink(t, conn, "client0")
	clientIP := netip.MustParsePrefix("192.0.2.10/24")
	require.NoError(t, conn.ChangeLink(client.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: client.Index, Prefix: clientIP}))
	sender := test.ListenUDP(t, clientIP.Addr())

	packet := []byte("across the bridge")
	written, err := sender.WriteToUDPAddrPort(packet, receiver.LocalAddr().(*net.UDPAddr).AddrPort())
	require.NoError(t, err)
	require.Equal(t, len(packet), written)
	var buffer [64]byte
	n, from, err := receiver.ReadFromUDPAddrPort(buffer[:])
	require.NoError(t, err)
	require.Equal(t, clientIP.Addr(), from.Addr())
	require.Equal(t, packet, buffer[:n])
}

func TestBridgeForwardsTrafficBetweenVethPeersCreatedInSeparateNamespaces(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("bridge0", route.Bridge))
	bridge := test.RouteLink(t, conn, "bridge0")
	up := route.LinkChange{Flags: route.Up, Change: route.Up}
	require.NoError(t, conn.ChangeLink(bridge.Index, up))
	localNames := test.InterfaceNames(t)

	endpoints := []struct {
		name    string
		address netip.Prefix
	}{
		{name: "port0", address: netip.MustParsePrefix("192.0.2.10/24")},
		{name: "eth0", address: netip.MustParsePrefix("192.0.2.20/24")},
	}
	var sockets [2]*net.UDPConn
	for i, endpoint := range endpoints {
		child, _ := test.NamespaceChild(t, namespace.Network)
		target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
		before := test.DescriptorCount(t)
		require.NoError(t, conn.AddVethWithPeerIn(route.VethConfig{Name: endpoint.name, PeerName: "eth0"}, target))
		require.Equal(t, before, test.DescriptorCount(t), "a successful request releases its duplicate")
		localNames = append(localNames, endpoint.name)
		require.ElementsMatch(t, localNames, test.InterfaceNames(t), "only the local endpoint appears in the source namespace")
		port := test.RouteLink(t, conn, endpoint.name)
		require.NoError(t, conn.SetLinkMaster(port.Index, bridge.Index))
		require.NoError(t, conn.ChangeLink(port.Index, up))

		test.InNetworkNamespace(t, target, func() {
			peer, err := net.InterfaceByName("eth0")
			require.NoError(t, err, "the peer has its final name in the destination namespace")
			peerConn := test.Route(t)
			require.NoError(t, peerConn.ChangeLink(peer.Index, up))
			require.NoError(t, peerConn.AddAddress(route.AddressConfig{Index: peer.Index, Prefix: endpoint.address}))
			sockets[i] = test.ListenUDP(t, endpoint.address.Addr())
		})
		require.NotNil(t, sockets[i])
	}
	require.NoError(t, conn.Close())

	packet := []byte("across the bridge")
	written, err := sockets[0].WriteToUDPAddrPort(packet, sockets[1].LocalAddr().(*net.UDPAddr).AddrPort())
	require.NoError(t, err)
	require.Equal(t, len(packet), written)
	var buffer [64]byte
	n, from, err := sockets[1].ReadFromUDPAddrPort(buffer[:])
	require.NoError(t, err)
	require.Equal(t, endpoints[0].address.Addr(), from.Addr())
	require.Equal(t, packet, buffer[:n])
}

func TestMoveLinkCanSucceedBeforeRenameIsRejected(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	child, _ := test.NamespaceChild(t, namespace.Network)
	target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
	conn := test.Route(t)
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "fixture", PeerName: "peer"}))
	peer := test.RouteLink(t, conn, "peer")
	before := test.DescriptorCount(t)

	// The target already has lo, while it can accept peer under its original name.
	require.ErrorIs(t, conn.MoveLink(peer.Index, target, route.LinkMove{Name: "lo"}), test.ErrExists)
	require.Equal(t, before, test.DescriptorCount(t), "the rejected request releases its duplicate")
	require.NotContains(t, test.InterfaceNames(t), "peer")
	test.InNetworkNamespace(t, target, func() {
		require.Contains(t, test.InterfaceNames(t), "peer", "the caller still owns the handle and the endpoint moved")
	})
}

func TestVethPairOutlivesConnectionAndDeletesAcrossNamespaces(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	child, _ := test.NamespaceChild(t, namespace.Network)
	target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
	conn := test.Route(t)
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "fixture", PeerName: "peer"}))
	peer := test.RouteLink(t, conn, "peer")
	require.NoError(t, conn.MoveLink(peer.Index, target, route.LinkMove{}))
	require.NoError(t, conn.Close())

	conn = test.Route(t)
	local := test.RouteLink(t, conn, "fixture")
	test.InNetworkNamespace(t, target, func() {
		require.Contains(t, test.InterfaceNames(t), "peer")
	})

	require.NoError(t, conn.DeleteLink(local.Index))
	require.NotContains(t, test.InterfaceNames(t), "fixture")
	test.InNetworkNamespace(t, target, func() {
		require.NotContains(t, test.InterfaceNames(t), "peer")
	})
}

func TestVethPeerIsRemovedWhenTargetNamespaceIsDestroyed(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	child, input := test.NamespaceChild(t, namespace.Network)
	target := test.OpenNamespace(t, test.NamespacePath(child.Process.Pid, "net"))
	conn := test.Route(t)
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "fixture", PeerName: "peer"}))
	peer := test.RouteLink(t, conn, "peer")
	require.NoError(t, conn.MoveLink(peer.Index, target, route.LinkMove{}))
	require.NoError(t, target.Close())
	require.Contains(t, test.InterfaceNames(t), "fixture", "the child still owns the destination namespace")

	require.NoError(t, input.Close())
	require.NoError(t, child.Wait())

	require.Eventually(t, func() bool {
		interfaces, err := net.Interfaces()
		return err == nil && !slices.ContainsFunc(interfaces, func(iface net.Interface) bool {
			return iface.Name == "fixture"
		})
	}, 5*time.Second, 10*time.Millisecond, "namespace destruction removes both ends of the pair")
}

func TestNamespaceWaitingChild(t *testing.T) {
	test.NamespaceWaitingChild(t)
}
