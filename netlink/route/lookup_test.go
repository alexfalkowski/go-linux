//go:build linux

package route_test

import (
	"net/netip"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/netlink/route"
	"github.com/stretchr/testify/require"
)

func TestLookupResolvesMarkedFlowAndMatchReturnsInstalledPrefix(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	fallback := test.RouteDummy(t, conn, "fallback0")
	selected := test.RouteDummy(t, conn, "policy0")

	for _, scenario := range []struct {
		name        string
		prefix      string
		destination string
		source      string
		family      route.Family
	}{
		{name: "IPv4", prefix: "198.51.100.0/24", destination: "198.51.100.7", source: "192.0.2.1/32", family: route.IPv4},
		{name: "IPv6", prefix: "2001:db8:1::/64", destination: "2001:db8:1::7", source: "2001:db8::1/128", family: route.IPv6},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			prefix := netip.MustParsePrefix(scenario.prefix)
			source := netip.MustParsePrefix(scenario.source)
			query := route.RouteQuery{Destination: netip.MustParseAddr(scenario.destination), Mark: 0x1234}
			require.NoError(t, conn.AddAddress(route.AddressConfig{Index: fallback, Prefix: source, Flags: route.NoDAD}))
			require.NoError(t, conn.AddRoute(route.RouteConfig{Destination: prefix, Index: fallback, Scope: route.LinkScope}))
			require.NoError(t, conn.AddRoute(route.RouteConfig{Destination: prefix, Index: selected, Scope: route.LinkScope, Table: 1001}))
			require.NoError(t, conn.AddRule(route.RuleConfig{
				Family: scenario.family, Priority: 100, Action: route.RuleLookup, Table: 1001,
				Selector: route.RuleSelector{Destination: prefix, Mark: 0x1200, MarkMask: 0xff00},
			}))

			resolved, err := conn.LookupRoute(query)
			require.NoError(t, err)
			require.Equal(t, query.Destination, resolved.Destination)
			require.Equal(t, selected, resolved.Index)
			require.Equal(t, route.Table(1001), resolved.Table)
			require.Equal(t, test.KernelRouteOutput(t, query.Destination, query.Mark), resolved.Index)

			matched, err := conn.MatchRoute(query)
			require.NoError(t, err)
			require.Equal(t, prefix, matched.Destination)
			require.Equal(t, resolved.Table, matched.Table)
			require.Equal(t, selected, matched.Index)

			query.Mark = 0x2234
			resolved, err = conn.LookupRoute(query)
			require.NoError(t, err)
			require.Equal(t, fallback, resolved.Index)
			require.Equal(t, route.MainTable, resolved.Table)
		})
	}
}

func TestLookupIPv6ReportsConfiguredPreferredSource(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	index := test.RouteDummy(t, conn, "preferred0")
	source := netip.MustParsePrefix("2001:db8::1/128")
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: index, Prefix: source, Flags: route.NoDAD}))
	require.NoError(t, conn.AddRoute(route.RouteConfig{
		Destination: netip.MustParsePrefix("2001:db8:1::/64"), PreferredSource: source.Addr(), Index: index,
	}))

	resolved, err := conn.LookupRoute(route.RouteQuery{Destination: netip.MustParseAddr("2001:db8:1::7")})
	require.NoError(t, err)
	require.Equal(t, source.Addr(), resolved.PreferredSource)
}

func TestLookupUsesTransportPortsInPolicySelection(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	fallback := test.RouteDummy(t, conn, "fallback0")
	selected := test.RouteDummy(t, conn, "policy0")
	prefix := netip.MustParsePrefix("198.51.100.7/32")
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: fallback, Prefix: netip.MustParsePrefix("192.0.2.1/32")}))
	require.NoError(t, conn.AddRoute(route.RouteConfig{Destination: prefix, Index: fallback, Scope: route.LinkScope}))
	require.NoError(t, conn.AddRoute(route.RouteConfig{Destination: prefix, Index: selected, Scope: route.LinkScope, Table: 1001}))
	require.NoError(t, conn.AddRule(route.RuleConfig{
		Family: route.IPv4, Priority: 100, Action: route.RuleLookup, Table: 1001,
		Selector: route.RuleSelector{
			IPProtocol: test.RouteUDPProtocol, SourcePorts: route.RulePortRange{Start: 12345, End: 12345},
			DestinationPorts: route.RulePortRange{Start: 54321, End: 54321},
		},
	}))

	query := route.RouteQuery{Destination: prefix.Addr(), IPProtocol: test.RouteUDPProtocol, SourcePort: 12345, DestinationPort: 54321}
	resolved, err := conn.LookupRoute(query)
	require.NoError(t, err)
	require.Equal(t, selected, resolved.Index)

	query.DestinationPort++
	resolved, err = conn.LookupRoute(query)
	require.NoError(t, err)
	require.Equal(t, fallback, resolved.Index)
}

func TestLookupMissPreservesErrnoAndConnection(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}

	conn := test.Route(t)
	destination := netip.MustParseAddr("198.51.100.7")
	query := route.RouteQuery{Destination: destination}

	resolved, err := conn.LookupRoute(query)
	require.ErrorIs(t, err, test.ErrNetworkUnreachable)
	require.Equal(t, route.RouteLookup{}, resolved)

	index := test.RouteDummy(t, conn, "local0")
	require.NoError(t, conn.AddAddress(route.AddressConfig{Index: index, Prefix: netip.PrefixFrom(destination, 32)}))
	resolved, err = conn.LookupRoute(query)
	require.NoError(t, err)
	require.Equal(t, route.Local, resolved.Type)
}

func TestLookupValidatesQueryBeforeIO(t *testing.T) {
	conn := test.Route(t)
	require.NoError(t, conn.Close())
	destination := netip.MustParseAddr("192.0.2.1")

	for _, scenario := range []struct {
		name  string
		query route.RouteQuery
	}{
		{name: "missing destination"},
		{name: "zone", query: route.RouteQuery{Destination: netip.MustParseAddr("fe80::1%lo")}},
		{name: "source family", query: route.RouteQuery{Destination: destination, Source: netip.IPv6Loopback()}},
		{name: "conflicting interfaces", query: route.RouteQuery{Destination: destination, InputIndex: 1, OutputIndex: 2}},
		{name: "invalid interface", query: route.RouteQuery{Destination: destination, OutputIndex: -1}},
		{name: "port without protocol", query: route.RouteQuery{Destination: destination, DestinationPort: 53}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			resolved, err := conn.LookupRoute(scenario.query)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Equal(t, route.RouteLookup{}, resolved)
		})
	}

	query := route.RouteQuery{Destination: destination}
	_, err := conn.LookupRoute(query)
	require.ErrorIs(t, err, os.ErrClosed)
	_, err = conn.MatchRoute(query)
	require.ErrorIs(t, err, os.ErrClosed)
}
