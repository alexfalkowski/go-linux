//go:build linux

package route_test

import (
	"net"
	"net/netip"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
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
	for _, scenario := range []struct {
		name        string
		family      route.Family
		destination string
	}{
		{name: "IPv4", family: route.IPv4, destination: "0.0.0.0/0"},
		{name: "IPv6", family: route.IPv6, destination: "::/0"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			event, err := route.ParseEvent(test.RouteDefaultRecord(t, scenario.family))
			require.NoError(t, err)
			require.Equal(t, route.DelRoute, event.Type)
			require.Equal(t, netip.MustParsePrefix(scenario.destination), event.Route.Destination)
			require.Equal(t, route.LocalTable, event.Route.Table)
		})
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

func TestNexthopEventsDistinguishForwardingFromBlackholes(t *testing.T) {
	event, err := route.ParseEvent(test.ForwardNexthopRecord(t))
	require.NoError(t, err)
	require.Equal(t, route.NewNexthop, event.Type)
	require.NotNil(t, event.Nexthop)
	require.Equal(t, route.ForwardNexthop, event.Nexthop.Kind)
	require.Equal(t, route.NexthopID(19), event.Nexthop.ID)
	require.Equal(t, route.IPv6, event.Nexthop.Family)
	require.Equal(t, 42, event.Nexthop.Index)
	require.Equal(t, netip.MustParseAddr("2001:db8::1"), event.Nexthop.Gateway)

	event, err = route.ParseEvent(test.BlackholeNexthopRecord(t))
	require.NoError(t, err)
	require.Equal(t, route.DelNexthop, event.Type)
	require.NotNil(t, event.Nexthop)
	require.Equal(t, route.BlackholeNexthop, event.Nexthop.Kind)
	require.Equal(t, route.NexthopID(23), event.Nexthop.ID)
	require.Equal(t, route.IPv4, event.Nexthop.Family)
	require.Zero(t, event.Nexthop.Index)
	require.False(t, event.Nexthop.Gateway.IsValid())
}

func TestNexthopDecoderRejectsMalformedRecords(t *testing.T) {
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
	require.Equal(t, route.Neighbor{
		Address:       netip.MustParseAddr("2001:db8::2"),
		HardwareAddr:  net.HardwareAddr{2, 1, 0, 0, 0, 1},
		Index:         42,
		State:         route.NeighborStale | 1<<15,
		Flags:         route.NeighborExternalLearned | test.RouteStickyNeighborFlag,
		ExtendedFlags: 1<<31 | 1,
		Type:          route.Unicast,
		Protocol:      route.StaticProtocol,
		Attributes:    attributes,
	}, entry)
}

func TestRuleDecoderPreservesSelectorsAndOpaqueAttributes(t *testing.T) {
	message, attributes := test.RouteRuleRecord(t)

	rule, err := route.ParseRule(message)
	require.NoError(t, err)
	require.Equal(t, route.Rule{
		Family:     route.IPv4,
		Table:      1001,
		Priority:   42,
		Action:     250,
		Flags:      route.RuleInvert | 1<<31,
		Protocol:   route.StaticProtocol,
		Attributes: attributes,
		Selector: route.RuleSelector{
			Source:           netip.MustParsePrefix("192.0.0.0/16"),
			Destination:      netip.MustParsePrefix("198.51.100.0/24"),
			InputInterface:   "fixture0",
			OutputInterface:  "fixture1",
			MarkMask:         0xff00,
			TOS:              8,
			IPProtocol:       test.RouteUDPProtocol,
			UIDRange:         &route.RuleUIDRange{Start: 0, End: 1000},
			SourcePorts:      route.RulePortRange{Start: 1000, End: 2000},
			DestinationPorts: route.RulePortRange{Start: 512, End: 512, Mask: 0xfff0},
		},
	}, rule)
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

func TestLinkMulticastDecodesGlobalMembership(t *testing.T) {
	message, attributes := test.LinkMulticastRecord(t)

	group, err := route.ParseLinkMulticast(message)
	require.NoError(t, err)
	require.Equal(t, route.LinkMulticast{
		Index: 42, Address: net.HardwareAddr{1, 0, 94, 0, 0, 1}, Users: 2,
		Flags: route.GlobalMembership | 1<<31, Attributes: attributes,
	}, group)

	message.Data = message.Data[:len(message.Data)-8]
	_, err = route.ParseLinkMulticast(message)
	require.ErrorIs(t, err, netlink.ErrMalformed)
}

func TestPacingOffloadDistinguishesAbsentDisabledAndMalformed(t *testing.T) {
	var link route.Link
	_, present, err := link.PacingOffload()
	require.NoError(t, err)
	require.False(t, present)
	link.Attributes = []netlink.Attribute{test.PacingAttribute(0)}
	mode, present, err := link.PacingOffload()
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, route.PacingDisabled, mode)
	link.Attributes = append(link.Attributes, test.PacingAttribute(1))
	_, _, err = link.PacingOffload()
	require.ErrorIs(t, err, netlink.ErrMalformed)
}
