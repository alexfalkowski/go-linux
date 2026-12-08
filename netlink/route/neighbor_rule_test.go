//go:build linux

package route_test

import (
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/stretchr/testify/require"
)

func TestNeighborLifecycleOnPrivateInterface(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("fixture0", route.Dummy))
	link := test.RouteLink(t, conn, "fixture0")
	listener := test.RouteListener(t, route.NeighborGroup)

	for _, scenario := range []struct {
		name    string
		address netip.Addr
		family  route.Family
	}{
		{name: "IPv4", address: netip.MustParseAddr("192.0.2.2"), family: route.IPv4},
		{name: "IPv6", address: netip.MustParseAddr("2001:db8::2"), family: route.IPv6},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			config := route.NeighborConfig{
				Index: link.Index, Address: scenario.address, State: route.NeighborPermanent,
				HardwareAddr: net.HardwareAddr{2, 0, 0, 0, 0, 1}, Protocol: route.StaticProtocol,
			}
			require.ErrorIs(t, conn.ChangeNeighbor(config), test.ErrNotExist)

			require.NoError(t, conn.AddNeighbor(config))
			require.ErrorIs(t, conn.AddNeighbor(config), test.ErrExists)
			event := test.RouteEvent(t, listener, func(event route.Event) bool {
				return event.Type == route.NewNeighbor && event.Neighbor.Address == config.Address
			})
			require.Equal(t, config.HardwareAddr, event.Neighbor.HardwareAddr)

			config.HardwareAddr = net.HardwareAddr{2, 0, 0, 0, 0, 2}
			require.NoError(t, conn.ChangeNeighbor(config))
			event = test.RouteEvent(t, listener, func(event route.Event) bool {
				return event.Type == route.NewNeighbor && event.Neighbor.Address == config.Address
			})
			require.Equal(t, config.HardwareAddr, event.Neighbor.HardwareAddr)
			hardwareAddr, err := test.KernelNeighborAddress(t, link.Index, config.Address)
			require.NoError(t, err)
			require.Equal(t, config.HardwareAddr, hardwareAddr)

			neighbors, err := conn.Neighbors(scenario.family)
			require.NoError(t, err)
			require.Len(t, neighbors, 1)
			require.Equal(t, config.Address, neighbors[0].Address)
			require.Equal(t, link.Index, neighbors[0].Index)
			require.Equal(t, config.State, neighbors[0].State)
			require.Equal(t, route.StaticProtocol, neighbors[0].Protocol)

			require.NoError(t, conn.DeleteNeighbor(link.Index, config.Address))
			event = test.RouteEvent(t, listener, func(event route.Event) bool {
				return event.Type == route.DelNeighbor && event.Neighbor.Address == config.Address
			})
			require.Equal(t, link.Index, event.Neighbor.Index)
			_, err = test.KernelNeighborAddress(t, link.Index, config.Address)
			require.ErrorIs(t, err, test.ErrNotExist)
			require.ErrorIs(t, conn.DeleteNeighbor(link.Index, config.Address), test.ErrNotExist)
		})
	}
}

func TestMaskedPolicyRuleSelectsPrivateTable(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("default0", route.Dummy))
	require.NoError(t, conn.AddLink("policy0", route.Dummy))
	fallback := test.RouteLink(t, conn, "default0")
	selected := test.RouteLink(t, conn, "policy0")
	require.NoError(t, conn.ChangeLink(fallback.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
	require.NoError(t, conn.ChangeLink(selected.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))

	for _, scenario := range []struct {
		name   string
		family route.Family
		group  route.Group
		prefix netip.Prefix
		addr   netip.Prefix
	}{
		{name: "IPv4", family: route.IPv4, group: route.IPv4RuleGroup, prefix: netip.MustParsePrefix("198.51.100.7/32"), addr: netip.MustParsePrefix("192.0.2.1/32")},
		{name: "IPv6", family: route.IPv6, group: route.IPv6RuleGroup, prefix: netip.MustParsePrefix("2001:db8:1::7/128"), addr: netip.MustParsePrefix("2001:db8::1/128")},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			listener := test.RouteListener(t, scenario.group)
			require.NoError(t, conn.AddAddress(route.AddressConfig{Index: fallback.Index, Prefix: scenario.addr, Flags: route.NoDAD}))
			require.NoError(t, conn.AddRoute(route.RouteConfig{Destination: scenario.prefix, Index: fallback.Index, Scope: route.LinkScope}))
			require.NoError(t, conn.AddRoute(route.RouteConfig{
				Destination: scenario.prefix, Index: selected.Index, Table: 1001, Scope: route.LinkScope,
			}))
			config := route.RuleConfig{
				Family: scenario.family, Priority: 100, Action: route.RuleLookup, Table: 1001, Protocol: route.StaticProtocol,
				Selector: route.RuleSelector{Destination: scenario.prefix, Mark: 0x1200, MarkMask: 0xff00},
			}
			destination := scenario.prefix.Addr()

			require.NoError(t, conn.AddRule(config))
			require.ErrorIs(t, conn.AddRule(config), test.ErrExists)
			event := test.RouteEvent(t, listener, func(event route.Event) bool {
				return event.Type == route.NewRule && event.Rule.Priority == config.Priority
			})
			require.Equal(t, config.Table, event.Rule.Table)
			require.Equal(t, config.Selector, event.Rule.Selector)

			rules, err := conn.Rules(scenario.family)
			require.NoError(t, err)
			require.Contains(t, rules, *event.Rule)
			require.Equal(t, selected.Index, test.KernelRouteOutput(t, destination, 0x1234))
			require.Equal(t, fallback.Index, test.KernelRouteOutput(t, destination, 0x2234))

			require.NoError(t, conn.DeleteRule(config))
			event = test.RouteEvent(t, listener, func(event route.Event) bool {
				return event.Type == route.DelRule && event.Rule.Priority == config.Priority
			})
			require.Equal(t, scenario.family, event.Rule.Family)
			require.Equal(t, fallback.Index, test.KernelRouteOutput(t, destination, 0x1234))
			require.ErrorIs(t, conn.DeleteRule(config), test.ErrNotExist)
		})
	}
}

func TestDeleteRuleKeepsCompetingMaskedRule(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	masked := route.RuleConfig{
		Family: route.IPv4, Priority: 100, Action: route.RuleNOP,
		Selector: route.RuleSelector{Mark: 0x1200, MarkMask: 0xff00},
	}
	exact := masked
	exact.Selector.MarkMask = 0
	require.NoError(t, conn.AddRule(masked))
	require.NoError(t, conn.AddRule(exact))

	require.NoError(t, conn.DeleteRule(exact))
	rules, err := conn.Rules(exact.Family)
	require.NoError(t, err)
	var remaining []route.RuleSelector
	for _, rule := range rules {
		if rule.Priority == exact.Priority {
			remaining = append(remaining, rule.Selector)
		}
	}

	require.Equal(t, []route.RuleSelector{masked.Selector}, remaining)
}

func TestNeighborRequestsValidateBeforeIO(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())
	address := netip.MustParseAddr("192.0.2.2")

	for _, config := range []route.NeighborConfig{
		{Index: 1},
		{Address: address},
		{Address: netip.MustParseAddr("fe80::1%eth0"), Index: 1},
		{Address: address, Index: 1, State: route.NeighborPermanent | route.NeighborStale},
		{Address: address, Index: 1, Flags: route.NeighborProxy},
		{Address: address, Index: 1, HardwareAddr: make(net.HardwareAddr, 33)},
	} {
		require.ErrorIs(t, conn.AddNeighbor(config), os.ErrInvalid, "%+v", config)
	}
	neighbors, err := conn.Neighbors(0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, neighbors)

	neighbors, err = conn.Neighbors(route.IPv6)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Nil(t, neighbors)
	require.ErrorIs(t, conn.DeleteNeighbor(1, address), os.ErrClosed)
}

func TestRuleRequestsValidateBeforeIO(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())

	for _, config := range []route.RuleConfig{
		{Action: route.RuleLookup, Table: 1},
		{Family: route.IPv4, Action: route.RuleLookup},
		{Family: route.IPv4, Action: route.RuleBlackhole, Table: 1},
		{Family: route.IPv4, Action: route.RuleGoto, Priority: 4, GotoPriority: 3},
		{Family: route.IPv4, Action: route.RuleNOP, Flags: route.RulePermanent},
		{Family: route.IPv4, Action: route.RuleNOP, Selector: route.RuleSelector{Source: netip.MustParsePrefix("2001:db8::/64")}},
		{Family: route.IPv4, Action: route.RuleNOP, Selector: route.RuleSelector{Destination: netip.MustParsePrefix("192.0.2.1/24")}},
		{Family: route.IPv4, Action: route.RuleNOP, Selector: route.RuleSelector{OutputInterface: "bad/name"}},
		{Family: route.IPv4, Action: route.RuleNOP, Selector: route.RuleSelector{UIDRange: &route.RuleUIDRange{Start: 4, End: 3}}},
		{Family: route.IPv4, Action: route.RuleNOP, Selector: route.RuleSelector{DestinationPorts: route.RulePortRange{Start: 80, End: 90, Mask: 0xfff0}}},
	} {
		require.ErrorIs(t, conn.AddRule(config), os.ErrInvalid, "%+v", config)
	}
	rules, err := conn.Rules(0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, rules)

	rules, err = conn.Rules(route.IPv4)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Nil(t, rules)
	require.ErrorIs(t, conn.DeleteRule(route.RuleConfig{Family: route.IPv4, Action: route.RuleNOP}), os.ErrClosed)
}

func TestRuleRejectsInvalidPrefixLengthsBeforeIO(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())
	invalidSource := netip.PrefixFrom(netip.MustParseAddr("192.0.2.1"), 33)
	invalidDestination := netip.PrefixFrom(netip.MustParseAddr("2001:db8::1"), 129)

	for _, config := range []route.RuleConfig{
		{Family: route.IPv4, Action: route.RuleBlackhole, Selector: route.RuleSelector{Source: invalidSource}},
		{Family: route.IPv6, Action: route.RuleBlackhole, Selector: route.RuleSelector{Destination: invalidDestination}},
	} {
		require.ErrorIs(t, conn.AddRule(config), os.ErrInvalid, "%+v", config)
		require.ErrorIs(t, conn.DeleteRule(config), os.ErrInvalid, "%+v", config)
	}
}

func TestNeighborListenerSkipsSharedBridgeForwardingRecords(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddLink("bridge0", route.Bridge))
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "port0", PeerName: "peer0"}))
	bridge := test.RouteLink(t, conn, "bridge0")
	port := test.RouteLink(t, conn, "port0")
	require.NoError(t, conn.SetLinkMaster(port.Index, bridge.Index))
	listener := test.RouteListener(t, route.NeighborGroup)

	test.AddBridgeForwardingEntry(t, port.Index, net.HardwareAddr{2, 0, 0, 0, 0, 8})
	events, err := listener.ReadEvents()

	require.NoError(t, err)
	require.Equal(t, []route.Event{}, events)
}

func TestRuleGotoReportsUnresolvedTarget(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	config := route.RuleConfig{
		Family: route.IPv4, Priority: 100, Action: route.RuleGoto, GotoPriority: 200, Flags: route.RuleInvert,
		Selector: route.RuleSelector{
			InputInterface: "absent0", UIDRange: &route.RuleUIDRange{Start: 0, End: 0},
			IPProtocol:       test.RouteUDPProtocol,
			SourcePorts:      route.RulePortRange{Start: 4096, End: 4096, Mask: 0xff00},
			DestinationPorts: route.RulePortRange{Start: 80, End: 90},
		},
	}

	require.NoError(t, conn.AddRule(config))
	rules, err := conn.Rules(route.IPv4)
	require.NoError(t, err)
	var matching []route.Rule
	for _, rule := range rules {
		if rule.Priority == config.Priority {
			matching = append(matching, rule)
		}
	}

	require.Len(t, matching, 1)
	require.Equal(t, config.Action, matching[0].Action)
	require.Equal(t, config.GotoPriority, matching[0].GotoPriority)
	require.Equal(t, route.RuleUnresolved|route.RuleInvert|route.RuleInputDetached, matching[0].Flags)
	require.Equal(t, config.Selector, matching[0].Selector)
	require.NoError(t, conn.DeleteRule(config))
}

func TestRejectedNeighborAddCanLeaveCacheEntry(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	require.NoError(t, conn.AddVeth(route.VethConfig{Name: "fixture0", PeerName: "peer0"}))
	link := test.RouteLink(t, conn, "fixture0")
	require.NoError(t, conn.ChangeLink(link.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
	// The address creates the IPv4 local table Linux uses to classify this neighbor as unicast.
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: link.Index, Prefix: netip.MustParsePrefix("192.0.2.1/24")}))
	config := route.NeighborConfig{
		Index: link.Index, Address: netip.MustParseAddr("192.0.2.2"), State: route.NeighborPermanent,
	}

	require.ErrorIs(t, conn.AddNeighbor(config), test.ErrInvalidArgument)
	neighbors, err := conn.Neighbors(route.IPv4)
	require.NoError(t, err)

	require.Len(t, neighbors, 1)
	require.Equal(t, config.Address, neighbors[0].Address)
	require.Equal(t, route.NeighborNone, neighbors[0].State)
	require.Empty(t, neighbors[0].HardwareAddr)
	require.NoError(t, conn.DeleteNeighbor(config.Index, config.Address))
}
