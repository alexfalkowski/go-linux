//go:build linux

package route_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/netlink"
	"github.com/alexfalkowski/go-linux/v2/netlink/route"
	"github.com/stretchr/testify/require"
)

func FuzzParseEvent(f *testing.F) {
	link, _ := test.RouteLinkRecord(f)
	address, _ := test.RouteAddressRecord(f)
	entry, _ := test.RouteRecord(f)
	neighbor, _ := test.RouteNeighborRecord(f)
	rule, _ := test.RouteRuleRecord(f)
	for _, message := range []netlink.Message{link, address, entry, neighbor, rule, test.RouteIPv6AddressRecord(f), test.RouteDefaultRecord(f, route.IPv6)} {
		f.Add(message.Header.Type, message.Data)
	}
	for _, fixture := range append(test.MalformedRouteRecords(f), test.MalformedNeighborRuleRecords(f)...) {
		f.Add(fixture.Message.Header.Type, fixture.Message.Data)
	}

	f.Fuzz(func(t *testing.T, kind uint16, data []byte) {
		event, err := route.ParseEvent(netlink.Message{Header: netlink.Header{Type: kind}, Data: data})
		if err != nil {
			require.Equal(t, route.Event{}, event, "malformed records must not leak partial typed state")
			return
		}
		require.EqualValues(t, kind, event.Type)
		var records int
		if event.Link != nil {
			records++
			require.Positive(t, event.Link.Index)
		}
		if event.Address != nil {
			records++
			require.True(t, event.Address.Prefix.IsValid(), "decoded address prefix")
		}
		if event.Route != nil {
			records++
			require.True(t, event.Route.Destination.IsValid(), "decoded route prefix")
		}
		if event.Neighbor != nil {
			records++
			require.True(t, event.Neighbor.Address.IsValid(), "decoded neighbor address")
		}
		if event.Rule != nil {
			records++
			require.Contains(t, []route.Family{route.IPv4, route.IPv6}, event.Rule.Family)
		}
		require.Equal(t, 1, records, "exactly one typed record per successful event")
	})
}
