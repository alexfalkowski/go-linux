//go:build linux

package route_test

import (
	"net"
	"net/netip"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/netlink"
	"github.com/alexfalkowski/go-linux/v2/netlink/route"
	"github.com/stretchr/testify/require"
)

func TestLinkDecoderPreservesLinuxFieldsAndUnknownAttributes(t *testing.T) {
	message, attributes := test.RouteLinkRecord(t)

	link, err := route.ParseLink(message)
	require.NoError(t, err)
	require.Equal(t, route.Link{
		Name: "fixture0", Kind: "future", Index: 42, MasterIndex: 17, HardwareType: test.RouteEthernetHardwareType,
		MTU: 1400, Flags: route.Up | 1<<31, Change: route.Up, HardwareAddr: net.HardwareAddr{1, 2, 3, 4, 5, 6}, Attributes: attributes,
	}, link)
	event, err := route.ParseEvent(message)
	require.NoError(t, err)
	require.Equal(t, route.Event{Type: route.NewLink, Link: &link}, event)
	message.Header.Type = uint16(route.DelLink)
	event, err = route.ParseEvent(message)
	require.NoError(t, err)
	require.Equal(t, route.DelLink, event.Type)
}

func TestAddressDecoderPreservesPeerAndExtendedFlags(t *testing.T) {
	message, attributes := test.RouteAddressRecord(t)

	address, err := route.ParseAddress(message)
	require.NoError(t, err)
	require.Equal(t, route.Address{
		Index: 42, Prefix: netip.MustParsePrefix("192.0.2.1/24"), Peer: netip.MustParseAddr("192.0.2.2"),
		Broadcast: netip.MustParseAddr("192.0.2.255"), Label: "fixture0:one", Scope: route.LinkScope,
		Flags: route.NoPrefixRoute | 1<<31, Priority: 42, Attributes: attributes,
	}, address)
	event, err := route.ParseEvent(message)
	require.NoError(t, err)
	require.Equal(t, route.Event{Type: route.NewAddress, Address: &address}, event)
}

func TestIPv6AddressDecoderFallsBackToHeaderFlags(t *testing.T) {
	message := test.RouteIPv6AddressRecord(t)

	event, err := route.ParseEvent(message)
	require.NoError(t, err)
	require.Equal(t, route.DelAddress, event.Type)
	require.Equal(t, netip.MustParsePrefix("2001:db8::1/64"), event.Address.Prefix)
	require.False(t, event.Address.Peer.IsValid(), "equal/absent peer is not synthesized")
	require.Equal(t, test.RouteSecondaryAddressFlag, event.Address.Flags, "fixed-header flags are fallback")
}

func TestRouteDecoderPreservesSelectorsAndExtendedTable(t *testing.T) {
	message, attributes := test.RouteRecord(t)

	entry, err := route.ParseRoute(message)
	require.NoError(t, err)
	require.Equal(t, route.Route{
		Destination: netip.MustParsePrefix("198.51.100.0/24"), Source: netip.MustParsePrefix("192.0.0.0/16"),
		Gateway: netip.MustParseAddr("192.0.2.254"), PreferredSource: netip.MustParseAddr("192.0.2.1"),
		Table: 1001, Priority: 42, Index: 12, InputIndex: 13, Protocol: route.StaticProtocol, Scope: route.LinkScope,
		Type: route.Unicast, Flags: 1 << 31, TOS: 8, Attributes: attributes,
	}, entry)
	event, err := route.ParseEvent(message)
	require.NoError(t, err)
	require.Equal(t, route.Event{Type: route.NewRoute, Route: &entry}, event)
}

func TestRouteDecoderSuppliesExplicitDefaultDestination(t *testing.T) {
	for _, family := range []route.Family{route.IPv4, route.IPv6} {
		event, err := route.ParseEvent(test.RouteDefaultRecord(t, family))
		require.NoError(t, err)
		require.Equal(t, route.DelRoute, event.Type)
		require.Equal(t, 0, event.Route.Destination.Bits(), "absent destination is explicit default route")
		require.True(t, event.Route.Destination.Addr().IsUnspecified(), "default route family address")
		require.Equal(t, family == route.IPv4, event.Route.Destination.Addr().Is4(), "default route preserves family")
		require.Equal(t, route.LocalTable, event.Route.Table)
	}
}

func TestRouteNextHopsPreservesWeightsFamiliesAndMetadata(t *testing.T) {
	message, metadata := test.RouteMultipathRecord(t)
	entry, err := route.ParseRoute(message)
	require.NoError(t, err)

	paths, err := entry.NextHops()
	require.NoError(t, err)
	require.Equal(t, route.NexthopID(100), paths.NexthopID)
	require.Len(t, paths.Multipath, 2)
	first := paths.Multipath[0]
	require.Equal(t, netip.MustParseAddr("2001:db8::1"), first.Gateway)
	require.Equal(t, route.OnLink|0x80, first.Flags)
	require.Equal(t, uint16(256), first.Weight)
	require.Equal(t, 12, first.Index)
	require.Contains(t, first.Attributes, metadata)
	require.Equal(t, route.RouteNextHop{Index: 13, Weight: 3}, paths.Multipath[1])
}

func TestRouteNextHopsRejectsMalformedNestedPaths(t *testing.T) {
	for _, fixture := range test.MalformedRoutePathRecords(t) {
		t.Run(fixture.Name, func(t *testing.T) {
			entry, err := route.ParseRoute(fixture.Message)
			require.NoError(t, err)

			paths, err := entry.NextHops()
			require.ErrorIs(t, err, netlink.ErrMalformed)
			require.Equal(t, route.RoutePaths{}, paths)
		})
	}
}

func TestNexthopDecoderPreservesGroupWeightsAndMetadata(t *testing.T) {
	message, attributes := test.NexthopGroupRecord(t)

	event, err := route.ParseEvent(message)
	require.NoError(t, err)
	require.Equal(t, route.NewNexthop, event.Type)
	require.Equal(t, route.Nexthop{
		ID: 100, Kind: route.GroupNexthop, GroupType: route.ResilientGroup, Protocol: route.StaticProtocol,
		Flags: 1 << 31, Attributes: attributes, Members: []route.NexthopMember{{ID: 101, Weight: 258}, {ID: 102, Weight: 65535}},
	}, *event.Nexthop)
}

func TestNexthopDecoderRejectsMalformedGroups(t *testing.T) {
	for _, fixture := range test.MalformedNexthopRecords(t) {
		t.Run(fixture.Name, func(t *testing.T) {
			record, err := route.ParseNexthop(fixture.Message)
			require.ErrorIs(t, err, netlink.ErrMalformed)
			require.Equal(t, route.Nexthop{}, record)
		})
	}
}

func TestDecodersRejectMalformedRecords(t *testing.T) {
	for _, fixture := range test.MalformedRouteRecords(t) {
		t.Run(fixture.Name, func(t *testing.T) {
			event, err := route.ParseEvent(fixture.Message)
			require.ErrorIs(t, err, netlink.ErrMalformed)
			require.Equal(t, route.Event{}, event)
		})
	}
}

func TestEventDecoderRejectsUnsupportedMessageTypes(t *testing.T) {
	_, err := route.ParseEvent(netlink.Message{Header: netlink.Header{Type: netlink.Noop}})
	require.ErrorIs(t, err, netlink.ErrUnexpectedReply)
}

func TestNeighborDecoderPreservesStateAndOpaqueAttributes(t *testing.T) {
	message, attributes := test.RouteNeighborRecord(t)

	entry, err := route.ParseNeighbor(message)
	require.NoError(t, err)
	require.Equal(t, netip.MustParseAddr("2001:db8::2"), entry.Address)
	require.EqualValues(t, []byte{2, 1, 0, 0, 0, 1}, entry.HardwareAddr)
	require.Equal(t, 42, entry.Index)
	require.Equal(t, route.NeighborStale|1<<15, entry.State)
	require.Equal(t, route.NeighborExternalLearned|test.RouteStickyNeighborFlag, entry.Flags)
	require.EqualValues(t, 1<<31|1, entry.ExtendedFlags)
	require.Equal(t, route.Unicast, entry.Type)
	require.Equal(t, route.StaticProtocol, entry.Protocol)
	require.Equal(t, attributes, entry.Attributes)
}

func TestRuleDecoderPreservesSelectorsAndOpaqueAttributes(t *testing.T) {
	message, attributes := test.RouteRuleRecord(t)

	rule, err := route.ParseRule(message)
	require.NoError(t, err)
	require.Equal(t, route.IPv4, rule.Family)
	require.Equal(t, route.Table(1001), rule.Table)
	require.EqualValues(t, 42, rule.Priority)
	require.EqualValues(t, 250, rule.Action)
	require.Equal(t, route.RuleInvert|1<<31, rule.Flags)
	require.Equal(t, route.StaticProtocol, rule.Protocol)
	require.Equal(t, route.RuleSelector{
		Source: netip.MustParsePrefix("192.0.0.0/16"), Destination: netip.MustParsePrefix("198.51.100.0/24"),
		InputInterface: "fixture0", OutputInterface: "fixture1", MarkMask: 0xff00, TOS: 8, IPProtocol: test.RouteUDPProtocol,
		UIDRange:         &route.RuleUIDRange{Start: 0, End: 1000},
		SourcePorts:      route.RulePortRange{Start: 1000, End: 2000},
		DestinationPorts: route.RulePortRange{Start: 512, End: 512, Mask: 0xfff0},
	}, rule.Selector)
	require.Equal(t, attributes, rule.Attributes)
}

func TestNeighborAndRuleDecodersRejectMalformedRecords(t *testing.T) {
	for _, fixture := range test.MalformedNeighborRuleRecords(t) {
		t.Run(fixture.Name, func(t *testing.T) {
			event, err := route.ParseEvent(fixture.Message)

			require.ErrorIs(t, err, netlink.ErrMalformed)
			require.Equal(t, route.Event{}, event)
		})
	}
}
