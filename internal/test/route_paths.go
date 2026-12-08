//go:build linux

package test

import (
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/route"
	"github.com/alexfalkowski/go-linux/v7/socket"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// NetlinkIPv6MultipathRoute builds a route request through two test interfaces.
// The caller selects the mutation flags for Conn.Execute.
func NetlinkIPv6MultipathRoute(tb testing.TB, prefix netip.Prefix, indices [2]int) netlink.Message {
	tb.Helper()
	gateways := [2]netip.Addr{netip.MustParseAddr("fe80::1"), netip.MustParseAddr("fe80::2")}
	pathSize := unix.SizeofRtNexthop + unix.SizeofRtAttr + len(gateways[0].As16())
	paths := make([]byte, 0, len(indices)*pathSize)
	for i, index := range indices {
		gateway := netlink.Attribute{Type: unix.RTA_GATEWAY, Data: gateways[i].AsSlice()}
		paths = append(paths, routeHopRecord(tb, uint32(index), 0, 0, gateway)...) //nolint:gosec // Kernel interface indices are positive s32 values.
	}
	header := make([]byte, unix.SizeofRtMsg)
	header[0], header[1] = unix.AF_INET6, uint8(prefix.Bits()) //nolint:gosec // An IPv6 prefix has at most 128 bits.
	header[4], header[5], header[7] = unix.RT_TABLE_MAIN, unix.RTPROT_BOOT, unix.RTN_UNICAST
	return routeMessage(tb, unix.RTM_NEWROUTE, header,
		netlink.Attribute{Type: unix.RTA_DST, Data: prefix.Addr().AsSlice()},
		netlink.Attribute{Type: unix.RTA_MULTIPATH, Data: paths},
	)
}

// RouteMultipathRecord builds an IPv4 route with a cross-family gateway and a
// second direct path. Its nested metadata is an opaque attribute.
func RouteMultipathRecord(tb testing.TB) (netlink.Message, netlink.Attribute) {
	tb.Helper()

	metadata := netlink.Attribute{Type: 300 | netlink.Nested, Data: []byte{7}}
	gateway := netip.MustParseAddr("2001:db8::1")
	via := binary.NativeEndian.AppendUint16(nil, unix.AF_INET6)
	via = append(via, gateway.AsSlice()...)
	first := routeHopRecord(tb, 12, unix.RTNH_F_ONLINK|0x80, 255,
		netlink.Attribute{Type: unix.RTA_VIA, Data: via}, metadata)
	second := routeHopRecord(tb, 13, 0, 2)
	message := routeMessage(tb, unix.RTM_NEWROUTE, routePathHeader(),
		netlink.Attribute{Type: unix.RTA_MULTIPATH, Data: append(first, second...)},
		netlink.Attribute{Type: 30, Data: binary.NativeEndian.AppendUint32(nil, 100)},
	)
	return message, metadata
}

// MalformedRoutePathRecords builds structurally valid route messages with
// malformed extended path attributes.
func MalformedRoutePathRecords(tb testing.TB) []RouteFixture {
	tb.Helper()
	direct := routeHopRecord(tb, 4, 0, 0)
	short := append([]byte(nil), direct...)
	binary.NativeEndian.PutUint16(short, unix.SizeofRtNexthop-1)
	overrun := append([]byte(nil), direct...)
	binary.NativeEndian.PutUint16(overrun, unix.SizeofRtNexthop+1)
	badAttribute := append(append([]byte(nil), direct...), []byte{3, 0, 1, 0}...)
	binary.NativeEndian.PutUint16(badAttribute, unix.SizeofRtNexthop+4) // Invalid NLA length 3 in either byte order.
	conflict := routeHopRecord(tb, 4, 0, 0,
		netlink.Attribute{Type: unix.RTA_GATEWAY, Data: []byte{192, 0, 2, 1}},
		netlink.Attribute{Type: unix.RTA_VIA, Data: append(binary.NativeEndian.AppendUint16(nil, unix.AF_INET), 192, 0, 2, 2)},
	)
	id := netlink.Attribute{Type: 30, Data: binary.NativeEndian.AppendUint32(nil, 100)}

	fixtures := make([]RouteFixture, 0, 8)
	for _, scenario := range []struct {
		name string
		data []byte
	}{
		{name: "empty multipath"},
		{name: "short path length", data: short},
		{name: "path overrun", data: overrun},
		{name: "malformed nested attribute", data: badAttribute},
		{name: "conflicting path gateways", data: conflict},
		{name: "trailing partial path", data: append(append([]byte(nil), direct...), 1)},
	} {
		message := routeMessage(tb, unix.RTM_NEWROUTE, routePathHeader(), netlink.Attribute{Type: unix.RTA_MULTIPATH, Data: scenario.data})
		fixtures = append(fixtures, RouteFixture{Name: scenario.name, Message: message})
	}
	fixtures = append(fixtures,
		RouteFixture{Name: "duplicate nexthop ID", Message: routeMessage(tb, unix.RTM_NEWROUTE, routePathHeader(), id, id)},
		RouteFixture{Name: "wrong VIA family width", Message: routeMessage(tb, unix.RTM_NEWROUTE, routePathHeader(),
			netlink.Attribute{Type: unix.RTA_VIA, Data: append(binary.NativeEndian.AppendUint16(nil, unix.AF_INET6), 192, 0, 2, 1)})},
	)
	return fixtures
}

// NexthopGroupRecord includes a two-byte encoded weight and opaque group metadata.
func NexthopGroupRecord(tb testing.TB) (netlink.Message, []netlink.Attribute) {
	tb.Helper()

	id := binary.NativeEndian.AppendUint32(nil, 100)
	members := append(binary.NativeEndian.AppendUint32(nil, 101), 0x01, 0x01, 0, 0)
	members = append(members, append(binary.NativeEndian.AppendUint32(nil, 102), 0xfe, 0xff, 0, 0)...)
	attributes := []netlink.Attribute{
		{Type: unix.NHA_ID, Data: id},
		{Type: unix.NHA_GROUP, Data: members},
		{Type: unix.NHA_GROUP_TYPE, Data: binary.NativeEndian.AppendUint16(nil, 1)},
		{Type: 300 | netlink.Nested, Data: []byte{7}},
	}
	header := make([]byte, unix.SizeofNhmsg)
	header[2] = unix.RTPROT_STATIC
	binary.NativeEndian.PutUint32(header[4:], 1<<31)
	return routeMessage(tb, unix.RTM_NEWNEXTHOP, header, attributes...), attributes
}

// ForwardNexthopRecord describes an IPv6 gateway reached through one interface.
func ForwardNexthopRecord(tb testing.TB) netlink.Message {
	tb.Helper()
	header := make([]byte, unix.SizeofNhmsg)
	header[0] = unix.AF_INET6
	return routeMessage(tb, unix.RTM_NEWNEXTHOP, header,
		netlink.Attribute{Type: unix.NHA_ID, Data: binary.NativeEndian.AppendUint32(nil, 19)},
		netlink.Attribute{Type: unix.NHA_OIF, Data: binary.NativeEndian.AppendUint32(nil, 42)},
		netlink.Attribute{Type: unix.NHA_GATEWAY, Data: netip.MustParseAddr("2001:db8::1").AsSlice()},
	)
}

// BlackholeNexthopRecord describes the removal of a discard nexthop.
func BlackholeNexthopRecord(tb testing.TB) netlink.Message {
	tb.Helper()
	header := make([]byte, unix.SizeofNhmsg)
	header[0] = unix.AF_INET
	return routeMessage(tb, unix.RTM_DELNEXTHOP, header,
		netlink.Attribute{Type: unix.NHA_ID, Data: binary.NativeEndian.AppendUint32(nil, 23)},
		netlink.Attribute{Type: unix.NHA_BLACKHOLE},
	)
}

// MalformedNexthopRecords builds invalid group, forwarding, and blackhole records.
func MalformedNexthopRecords(tb testing.TB) []RouteFixture {
	tb.Helper()
	header := make([]byte, unix.SizeofNhmsg)
	id := netlink.Attribute{Type: unix.NHA_ID, Data: binary.NativeEndian.AppendUint32(nil, 100)}
	ipv4 := make([]byte, unix.SizeofNhmsg)
	ipv4[0] = unix.AF_INET
	index := netlink.Attribute{Type: unix.NHA_OIF, Data: binary.NativeEndian.AppendUint32(nil, 42)}
	blackhole := netlink.Attribute{Type: unix.NHA_BLACKHOLE}
	return []RouteFixture{
		{Name: "short nexthop header", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, header[:len(header)-1])},
		{Name: "missing nexthop ID", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, header)},
		{Name: "duplicate nexthop ID", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, header, id, id)},
		{Name: "zero interface index", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, ipv4, id,
			netlink.Attribute{Type: unix.NHA_OIF, Data: binary.NativeEndian.AppendUint32(nil, 0)})},
		{Name: "interface index exceeds signed range", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, ipv4, id,
			netlink.Attribute{Type: unix.NHA_OIF, Data: binary.NativeEndian.AppendUint32(nil, 1<<31)})},
		{Name: "short interface index", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, ipv4, id,
			netlink.Attribute{Type: unix.NHA_OIF, Data: []byte{42}})},
		{Name: "gateway has wrong address family", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, ipv4, id, index,
			netlink.Attribute{Type: unix.NHA_GATEWAY, Data: netip.IPv6Loopback().AsSlice()})},
		{Name: "blackhole flag has payload", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, ipv4, id,
			netlink.Attribute{Type: unix.NHA_BLACKHOLE, Data: []byte{1}})},
		{Name: "blackhole with forwarding interface", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, ipv4, id, index, blackhole)},
		{Name: "truncated group member", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, header, id,
			netlink.Attribute{Type: unix.NHA_GROUP, Data: []byte{1}})},
		{Name: "overflowing group weight", Message: routeMessage(tb, unix.RTM_NEWNEXTHOP, header, id,
			netlink.Attribute{Type: unix.NHA_GROUP, Data: append(binary.NativeEndian.AppendUint32(nil, 101), 0xff, 0xff, 0, 0)})},
	}
}

// SetSingleBucketResilientGroup creates or replaces a resilient group in the
// test's private network namespace. A recently used bucket is ineligible for
// immediate migration, and a one-second imbalance timer lets delayed upkeep
// migrate it while it is still within the idle interval.
func SetSingleBucketResilientGroup(t *testing.T, flags netlink.Flags, id route.NexthopID, members [2]route.NexthopMember) {
	t.Helper()

	conn := Netlink(t, socket.Route, netlink.Options{Validation: netlink.StrictValidation})
	entries := make([]byte, len(members)*unix.SizeofNexthopGrp)
	for i, member := range members {
		entry := entries[i*unix.SizeofNexthopGrp:]
		binary.NativeEndian.PutUint32(entry, uint32(member.ID))
		weight := member.Weight - 1
		entry[4], entry[5] = byte(weight&0xff), byte(weight>>8)
	}
	// The resilient group attributes are defined in Linux UAPI linux/nexthop.h.
	const (
		nhaResGroup                = 12
		nhaResGroupBuckets         = 1
		nhaResGroupIdleTimer       = 2
		nhaResGroupUnbalancedTimer = 3
		clockTicksPerSecond        = 100
	)
	resilient, err := netlink.MarshalAttributes([]netlink.Attribute{
		{Type: nhaResGroupBuckets, Data: binary.NativeEndian.AppendUint16(nil, 1)},
		{Type: nhaResGroupIdleTimer, Data: binary.NativeEndian.AppendUint32(nil, 30*clockTicksPerSecond)},
		{Type: nhaResGroupUnbalancedTimer, Data: binary.NativeEndian.AppendUint32(nil, clockTicksPerSecond)},
	})
	require.NoError(t, err)
	request := routeMessage(t, unix.RTM_NEWNEXTHOP, make([]byte, unix.SizeofNhmsg),
		netlink.Attribute{Type: unix.NHA_ID, Data: binary.NativeEndian.AppendUint32(nil, uint32(id))},
		netlink.Attribute{Type: unix.NHA_GROUP, Data: entries},
		netlink.Attribute{Type: unix.NHA_GROUP_TYPE, Data: binary.NativeEndian.AppendUint16(nil, uint16(route.ResilientGroup))},
		netlink.Attribute{Type: nhaResGroup | netlink.Nested, Data: resilient},
	)
	request.Header.Flags = flags

	_, err = conn.Execute(request)
	require.NoError(t, err)
}

// NewNexthopBucketMessage is the type of a kernel resilient-bucket update.
const NewNexthopBucketMessage = unix.RTM_NEWNEXTHOPBUCKET

// NetlinkNexthopListener receives bounded nexthop multicast datagrams before
// route-level decoding or filtering.
func NetlinkNexthopListener(t *testing.T) *netlink.Listener {
	t.Helper()
	listener, err := netlink.Listen(socket.Route, netlink.Options{}, unix.RTNLGRP_NEXTHOP)
	require.NoError(t, err)
	Cleanup(t, listener)
	require.NoError(t, listener.SetReadDeadline(time.Now().Add(5*time.Second)))
	return listener
}

func routePathHeader() []byte {
	return []byte{unix.AF_INET, 0, 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_STATIC, 0, unix.RTN_UNICAST, 0, 0, 0, 0}
}

func routeHopRecord(tb testing.TB, index uint32, flags, encodedWeight uint8, attributes ...netlink.Attribute) []byte {
	tb.Helper()

	nested, err := netlink.MarshalAttributes(attributes)
	require.NoError(tb, err)
	data := make([]byte, unix.SizeofRtNexthop, unix.SizeofRtNexthop+len(nested))
	binary.NativeEndian.PutUint16(data, uint16(cap(data))) //nolint:gosec // Fixture lengths are below uint16.
	data[2], data[3] = flags, encodedWeight
	binary.NativeEndian.PutUint32(data[4:], index)
	return append(data, nested...)
}
