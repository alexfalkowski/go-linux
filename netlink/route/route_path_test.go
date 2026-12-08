//go:build linux

package route_test

import (
	"net/netip"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/stretchr/testify/require"
)

func TestInlineMultipathLifecycle(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	first := test.RouteDummy(t, conn, "uplink0")
	second := test.RouteDummy(t, conn, "uplink1")

	for _, scenario := range []struct {
		name        string
		prefix      string
		destination string
		source      string
		gateways    [2]string
		group       route.Group
	}{
		{
			name: "IPv4", prefix: "198.51.100.0/24", destination: "198.51.100.7", source: "192.0.2.1/32",
			gateways: [2]string{"192.0.2.2", "192.0.2.3"}, group: route.IPv4RouteGroup,
		},
		{
			name: "IPv6", prefix: "2001:db8:1::/64", destination: "2001:db8:1::7", source: "2001:db8::1/128",
			gateways: [2]string{"fe80::1", "fe80::2"}, group: route.IPv6RouteGroup,
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.NoError(t, conn.AddAddress(route.AddressConfig{
				Index: first, Prefix: netip.MustParsePrefix(scenario.source), Flags: route.NoDAD,
			}))
			listener := test.RouteListener(t, scenario.group)
			config := route.RouteConfig{Destination: netip.MustParsePrefix(scenario.prefix), Priority: 100}
			query := route.RouteQuery{Destination: netip.MustParseAddr(scenario.destination)}
			paths := route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{
				{Index: first, Gateway: netip.MustParseAddr(scenario.gateways[0]), Flags: route.OnLink, Weight: 1},
				{Index: second, Gateway: netip.MustParseAddr(scenario.gateways[1]), Flags: route.OnLink, Weight: 256},
			}}

			require.NoError(t, conn.AddRouteWithPaths(config, paths))
			added := test.RouteEvent(t, listener, func(event route.Event) bool {
				return event.Type == route.NewRoute && event.Route.Destination == config.Destination
			})
			observed, err := added.Route.NextHops()
			require.NoError(t, err)
			require.Len(t, observed.Multipath, 2)
			for i, hop := range observed.Multipath {
				require.Equal(t, paths.Multipath[i].Index, hop.Index)
				require.Equal(t, paths.Multipath[i].Gateway, hop.Gateway)
				require.Equal(t, paths.Multipath[i].Weight, hop.Weight)
				require.NotZero(t, hop.Flags&route.OnLink)
			}

			resolved, err := conn.LookupRoute(query)
			require.NoError(t, err)
			require.Contains(t, []int{first, second}, resolved.Index)
			require.Equal(t, test.KernelRouteOutput(t, query.Destination, 0), resolved.Index)

			paths.Multipath[0].Weight = 7
			require.NoError(t, conn.ChangeRouteWithPaths(config, paths))
			changed, err := conn.MatchRoute(query)
			require.NoError(t, err)
			require.Equal(t, config.Priority, changed.Priority)
			observed, err = changed.NextHops()
			require.NoError(t, err)
			require.Len(t, observed.Multipath, 2)
			weights := make(map[int]uint16, len(observed.Multipath))
			for _, hop := range observed.Multipath {
				weights[hop.Index] = hop.Weight
			}
			require.Equal(t, map[int]uint16{first: 7, second: 256}, weights)

			require.NoError(t, conn.DeleteRouteWithPaths(config, paths))
			_, err = conn.LookupRoute(query)
			require.ErrorIs(t, err, test.ErrNetworkUnreachable)
		})
	}
}

func TestIPv4InlinePathsPreserveIPv6Gateway(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	index := test.RouteDummy(t, conn, "uplink0")
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: index, Prefix: netip.MustParsePrefix("192.0.2.1/32")}))
	config := route.RouteConfig{Destination: netip.MustParsePrefix("198.51.100.0/24")}
	gateway := netip.MustParseAddr("fe80::1")
	paths := route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{
		{Index: index, Gateway: gateway, Flags: route.OnLink, Weight: 1},
	}}

	require.NoError(t, conn.AddRouteWithPaths(config, paths))
	query := route.RouteQuery{Destination: netip.MustParseAddr("198.51.100.7")}
	resolved, err := conn.LookupRoute(query)
	require.NoError(t, err)
	require.Equal(t, gateway, resolved.Gateway)
	require.Equal(t, index, resolved.Index)

	matched, err := conn.MatchRoute(query)
	require.NoError(t, err)
	require.Equal(t, config.Destination, matched.Destination)
	observed, err := matched.NextHops()
	require.NoError(t, err)
	require.Equal(t, route.RoutePaths{Via: gateway}, observed)
}

func TestIPv6MultipathDeletionCanRemoveOnePathBeforeError(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	first := test.RouteDummy(t, conn, "uplink0")
	second := test.RouteDummy(t, conn, "uplink1")
	require.NoError(t, conn.AddAddress(route.AddressConfig{
		Index: second, Prefix: netip.MustParsePrefix("2001:db8::1/128"), Flags: route.NoDAD,
	}))
	config := route.RouteConfig{Destination: netip.MustParsePrefix("2001:db8:1::/64"), Priority: 100}
	paths := route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{
		{Index: first, Gateway: netip.MustParseAddr("fe80::1"), Weight: 1},
		{Index: second, Gateway: netip.MustParseAddr("fe80::2"), Weight: 1},
	}}
	require.NoError(t, conn.AddRouteWithPaths(config, paths))
	paths.Multipath[1].Gateway = netip.MustParseAddr("fe80::3")

	require.ErrorIs(t, conn.DeleteRouteWithPaths(config, paths), test.ErrNoProcess)
	matched, err := conn.MatchRoute(route.RouteQuery{Destination: netip.MustParseAddr("2001:db8:1::7")})
	require.NoError(t, err)
	require.Equal(t, second, matched.Index)
	require.Equal(t, netip.MustParseAddr("fe80::2"), matched.Gateway)
}

func TestIPv6InlineDeletionCanRemoveObjectBackedRoute(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	first := test.RouteDummy(t, conn, "uplink0")
	second := test.RouteDummy(t, conn, "uplink1")
	object := route.NexthopConfig{ID: 11, Family: route.IPv6, Index: first, Gateway: netip.MustParseAddr("fe80::1")}
	require.NoError(t, conn.AddNexthop(object))
	config := route.RouteConfig{Destination: netip.MustParsePrefix("2001:db8:1::/64"), Priority: 100}
	require.NoError(t, conn.AddRouteWithPaths(config, route.RoutePathConfig{NexthopID: object.ID}))
	paths := route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{
		{Index: second, Gateway: netip.MustParseAddr("fe80::2"), Weight: 1},
	}}

	require.NoError(t, conn.DeleteRouteWithPaths(config, paths))
	_, err := conn.MatchRoute(route.RouteQuery{Destination: netip.MustParseAddr("2001:db8:1::7")})
	require.ErrorIs(t, err, test.ErrNetworkUnreachable)
	_, err = conn.Nexthop(object.ID)
	require.NoError(t, err)
}

func TestRoutePathRequestsValidateBeforeIO(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())
	config := route.RouteConfig{Destination: netip.MustParsePrefix("192.0.2.0/24")}

	for _, scenario := range []struct {
		name  string
		paths route.RoutePathConfig
	}{
		{name: "missing path"},
		{name: "conflicting forms", paths: route.RoutePathConfig{
			Multipath: []route.RouteNextHopConfig{{Index: 2, Weight: 1}}, NexthopID: 7,
		}},
		{name: "zero weight", paths: route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{{Index: 2}}}},
		{name: "excess weight", paths: route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{{Index: 2, Weight: 257}}}},
		{name: "OnLink needs gateway", paths: route.RoutePathConfig{Multipath: []route.RouteNextHopConfig{{Index: 2, Weight: 1, Flags: route.OnLink}}}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.ErrorIs(t, conn.AddRouteWithPaths(config, scenario.paths), os.ErrInvalid)
		})
	}

	paths := route.RoutePathConfig{NexthopID: 7}
	require.ErrorIs(t, conn.AddRouteWithPaths(config, paths), os.ErrClosed)
	config.Index = 2
	require.ErrorIs(t, conn.ChangeRouteWithPaths(config, paths), os.ErrInvalid)
}
