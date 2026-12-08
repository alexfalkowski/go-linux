//go:build linux

package route_test

import (
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/stretchr/testify/require"
)

func TestRoutesFollowReferencedNexthopGroupReplacement(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	first := test.RouteDummy(t, conn, "uplink0")
	second := test.RouteDummy(t, conn, "uplink1")
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: first, Prefix: netip.MustParsePrefix("192.0.2.1/32")}))
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: second, Prefix: netip.MustParsePrefix("192.0.2.2/32")}))
	listener := test.RouteListener(t, route.NexthopGroup)
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 11, Family: route.IPv4, Index: first, Protocol: route.StaticProtocol}))
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 12, Family: route.IPv4, Index: second, Protocol: route.StaticProtocol}))

	group := route.NexthopConfig{
		ID: 13, Kind: route.GroupNexthop, Members: []route.NexthopMember{{ID: 11, Weight: 257}, {ID: 12, Weight: 2}},
	}
	config := route.RouteConfig{Destination: netip.MustParsePrefix("198.51.100.0/24")}
	paths := route.RoutePathConfig{NexthopID: group.ID}
	query := route.RouteQuery{Destination: netip.MustParseAddr("198.51.100.7")}

	require.ErrorIs(t, conn.ChangeNexthop(group), test.ErrNotExist)
	require.NoError(t, conn.AddNexthop(group))
	require.ErrorIs(t, conn.AddNexthop(group), test.ErrExists)
	added := test.RouteEvent(t, listener, func(event route.Event) bool {
		return event.Type == route.NewNexthop && event.Nexthop.ID == group.ID
	})
	require.Equal(t, group.Members, added.Nexthop.Members)

	require.NoError(t, conn.AddRouteWithPaths(config, paths))
	matched, err := conn.MatchRoute(query)
	require.NoError(t, err)
	observed, err := matched.NextHops()
	require.NoError(t, err)
	require.Equal(t, group.ID, observed.NexthopID)

	group.Members = group.Members[1:]
	require.NoError(t, conn.ChangeNexthop(group))
	changed := test.RouteEvent(t, listener, func(event route.Event) bool {
		return event.Type == route.NewNexthop && event.Nexthop.ID == group.ID
	})
	require.Equal(t, group.Members, changed.Nexthop.Members)
	resolved, err := conn.LookupRoute(query)
	require.NoError(t, err)
	require.Equal(t, second, resolved.Index)
	require.Equal(t, second, test.KernelRouteOutput(t, query.Destination, 0))

	require.ErrorIs(t, conn.DeleteRouteWithPaths(config, route.RoutePathConfig{NexthopID: 11}), test.ErrNoProcess)
	require.NoError(t, conn.DeleteRouteWithPaths(config, paths))
	_, err = conn.LookupRoute(query)
	require.ErrorIs(t, err, test.ErrNetworkUnreachable)
	entry, err := conn.Nexthop(group.ID)
	require.NoError(t, err)
	require.Equal(t, group.Members, entry.Members)
}

func TestNexthopDeletionRemovesDependentIPv6Route(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	index := test.RouteDummy(t, conn, "uplink0")
	require.NoError(t, conn.AddAddress(route.AddressConfig{
		Index: index, Prefix: netip.MustParsePrefix("2001:db8::1/128"), Flags: route.NoDAD,
	}))
	listener := test.RouteListener(t, route.NexthopGroup)
	config := route.NexthopConfig{
		ID: 11, Family: route.IPv6, Index: index, Gateway: netip.MustParseAddr("fe80::1"), Flags: route.OnLink, Protocol: route.StaticProtocol,
	}
	destination := netip.MustParseAddr("2001:db8:1::7")
	query := route.RouteQuery{Destination: destination}
	require.NoError(t, conn.AddNexthop(config))
	require.NoError(t, conn.AddRouteWithPaths(
		route.RouteConfig{Destination: netip.MustParsePrefix("2001:db8:1::/64")}, route.RoutePathConfig{NexthopID: config.ID},
	))

	resolved, err := conn.LookupRoute(query)
	require.NoError(t, err)
	require.Equal(t, index, resolved.Index)
	require.Equal(t, config.Gateway, resolved.Gateway)
	matched, err := conn.MatchRoute(query)
	require.NoError(t, err)
	observed, err := matched.NextHops()
	require.NoError(t, err)
	require.Equal(t, config.ID, observed.NexthopID)

	require.NoError(t, conn.DeleteNexthop(config.ID))
	removed := test.RouteEvent(t, listener, func(event route.Event) bool {
		return event.Type == route.DelNexthop && event.Nexthop.ID == config.ID
	})
	require.Equal(t, route.IPv6, removed.Nexthop.Family)
	require.Equal(t, config.Gateway, removed.Nexthop.Gateway)
	require.ErrorIs(t, conn.DeleteNexthop(config.ID), test.ErrNotExist)

	_, err = conn.Nexthop(config.ID)
	require.ErrorIs(t, err, test.ErrNotExist)
	_, err = conn.LookupRoute(query)
	require.ErrorIs(t, err, test.ErrNetworkUnreachable)
}

func TestNexthopsDumpIncludesBlackholeAndGroupObjects(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	index := test.RouteDummy(t, conn, "uplink0")
	loopback := test.RouteLink(t, conn, "lo")
	require.NoError(t, conn.ChangeLink(loopback.Index, route.LinkChange{Flags: route.Up, Change: route.Up}))
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 21, Family: route.IPv4, Kind: route.BlackholeNexthop}))
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 22, Family: route.IPv6, Index: index}))
	members := []route.NexthopMember{{ID: 22, Weight: 65535}}
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 23, Kind: route.GroupNexthop, Members: members}))

	entries, err := conn.Nexthops()
	require.NoError(t, err)
	require.Len(t, entries, 3)
	recordByID := make(map[route.NexthopID]route.Nexthop, len(entries))
	for _, record := range entries {
		recordByID[record.ID] = record
	}
	require.Equal(t, route.BlackholeNexthop, recordByID[21].Kind)
	require.Equal(t, route.IPv6, recordByID[22].Family)
	require.Equal(t, index, recordByID[22].Index)
	require.Equal(t, route.GroupNexthop, recordByID[23].Kind)
	require.Equal(t, route.HashThresholdGroup, recordByID[23].GroupType)
	require.Equal(t, members, recordByID[23].Members)
}

func TestNexthopListenerSkipsResilientBucketUpdates(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	first := test.RouteDummy(t, conn, "uplink0")
	second := test.RouteDummy(t, conn, "uplink1")
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: first, Prefix: netip.MustParsePrefix("192.0.2.1/32")}))
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: second, Prefix: netip.MustParsePrefix("192.0.2.2/32")}))
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 11, Family: route.IPv4, Index: first}))
	require.NoError(t, conn.AddNexthop(route.NexthopConfig{ID: 12, Family: route.IPv4, Index: second}))
	const groupID route.NexthopID = 13
	members := [2]route.NexthopMember{{ID: 11, Weight: 2}, {ID: 12, Weight: 1}}
	test.SetSingleBucketResilientGroup(t, netlink.Create|netlink.Exclusive, groupID, members)
	require.NoError(t, conn.AddRouteWithPaths(
		route.RouteConfig{Destination: netip.MustParsePrefix("198.51.100.0/24")},
		route.RoutePathConfig{NexthopID: groupID},
	))

	// A lookup in the migration tick is indistinguishable from an unused bucket.
	time.Sleep(20 * time.Millisecond)
	destination := netip.MustParseAddr("198.51.100.7")
	require.Equal(t, first, test.KernelRouteOutput(t, destination, 0))
	listener := test.RouteListener(t, route.NexthopGroup)
	wire := test.NetlinkNexthopListener(t)

	members[0].Weight, members[1].Weight = 1, 2
	test.SetSingleBucketResilientGroup(t, netlink.Replace, groupID, members)

	events, err := listener.ReadEvents()
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, route.NewNexthop, events[0].Type)
	require.Equal(t, groupID, events[0].Nexthop.ID)

	_, err = wire.ReadMessages()
	require.NoError(t, err)
	bucketMessages, err := wire.ReadMessages()
	require.NoError(t, err)
	require.Len(t, bucketMessages, 1)
	require.EqualValues(t, test.NewNexthopBucketMessage, bucketMessages[0].Header.Type)

	events, err = listener.ReadEvents()
	require.NoError(t, err)
	require.Empty(t, events)
}

func TestNexthopRequestsValidateBeforeIO(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())

	for _, scenario := range []struct {
		name   string
		config route.NexthopConfig
	}{
		{name: "missing ID", config: route.NexthopConfig{Family: route.IPv4, Index: 1}},
		{name: "missing interface", config: route.NexthopConfig{ID: 1, Family: route.IPv4}},
		{name: "wrong gateway family", config: route.NexthopConfig{ID: 1, Family: route.IPv4, Index: 1, Gateway: netip.IPv6Loopback()}},
		{name: "blackhole interface", config: route.NexthopConfig{ID: 1, Kind: route.BlackholeNexthop, Family: route.IPv4, Index: 1}},
		{name: "duplicate member", config: route.NexthopConfig{
			ID: 1, Kind: route.GroupNexthop, Members: []route.NexthopMember{{ID: 2, Weight: 1}, {ID: 2, Weight: 2}},
		}},
		{name: "own ID", config: route.NexthopConfig{ID: 1, Kind: route.GroupNexthop, Members: []route.NexthopMember{{ID: 1, Weight: 1}}}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.ErrorIs(t, conn.AddNexthop(scenario.config), os.ErrInvalid)
		})
	}

	_, err := conn.Nexthop(0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, conn.DeleteNexthop(0), os.ErrInvalid)
	_, err = conn.Nexthop(1)
	require.ErrorIs(t, err, os.ErrClosed)
}
