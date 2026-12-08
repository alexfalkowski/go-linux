//go:build linux

package test

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/socket"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// KernelNeighborAddress reads one entry with RTM_GETNEIGH, independently of
// the route package's dump and parser. Missing entries preserve ENOENT.
func KernelNeighborAddress(t *testing.T, index int, address netip.Addr) (net.HardwareAddr, error) {
	t.Helper()
	conn := Netlink(t, socket.Route, netlink.Options{Validation: netlink.StrictValidation})
	header := make([]byte, unix.SizeofNdMsg)
	header[0] = routeAddressFamily(address)
	binary.NativeEndian.PutUint32(header[4:], uint32(index)) //nolint:gosec // Fixture interface index.
	request := routeMessage(t, unix.RTM_GETNEIGH, header, netlink.Attribute{Type: unix.NDA_DST, Data: address.AsSlice()})
	reply, err := conn.Execute(request)
	if err != nil {
		return nil, err
	}

	require.Len(t, reply.Messages, 1)
	message := reply.Messages[0]
	require.EqualValues(t, unix.RTM_NEWNEIGH, message.Header.Type)
	require.GreaterOrEqual(t, len(message.Data), unix.SizeofNdMsg)
	attributes, err := netlink.UnmarshalAttributes(message.Data[unix.SizeofNdMsg:])
	require.NoError(t, err)
	for _, attribute := range attributes {
		if attribute.ID() == unix.NDA_LLADDR {
			return attribute.Data, nil
		}
	}
	return nil, nil
}

// KernelRouteOutput asks Linux to resolve a marked flow with RTM_GETROUTE and
// reads its selected output interface without the route package's parser.
func KernelRouteOutput(t *testing.T, destination netip.Addr, mark uint32) int {
	t.Helper()
	conn := Netlink(t, socket.Route, netlink.Options{Validation: netlink.StrictValidation})
	header := make([]byte, unix.SizeofRtMsg)
	header[0] = routeAddressFamily(destination)
	header[1] = uint8(destination.BitLen()) //nolint:gosec // An IP address has at most 128 bits.
	request := routeMessage(t, unix.RTM_GETROUTE, header,
		netlink.Attribute{Type: unix.RTA_DST, Data: destination.AsSlice()},
		netlink.Attribute{Type: unix.RTA_MARK, Data: binary.NativeEndian.AppendUint32(nil, mark)},
	)
	reply, err := conn.Execute(request)
	require.NoError(t, err)
	require.Len(t, reply.Messages, 1)
	message := reply.Messages[0]
	require.EqualValues(t, unix.RTM_NEWROUTE, message.Header.Type)
	require.GreaterOrEqual(t, len(message.Data), unix.SizeofRtMsg)
	attributes, err := netlink.UnmarshalAttributes(message.Data[unix.SizeofRtMsg:])
	require.NoError(t, err)
	for _, attribute := range attributes {
		if attribute.ID() == unix.RTA_OIF {
			index, err := attribute.Uint32()
			require.NoError(t, err)
			return int(index)
		}
	}

	require.FailNow(t, "route lookup omitted the output interface")
	return 0
}

// RouteUDPProtocol is Linux IPPROTO_UDP for policy-routing selectors.
const RouteUDPProtocol = unix.IPPROTO_UDP

// AddBridgeForwardingEntry adds a static fixture to the port's bridge FDB.
// Call only inside a private network namespace with that port already enslaved.
func AddBridgeForwardingEntry(t *testing.T, index int, address net.HardwareAddr) {
	t.Helper()
	conn := Netlink(t, socket.Route, netlink.Options{})
	header := make([]byte, unix.SizeofNdMsg)
	header[0], header[10] = unix.AF_BRIDGE, unix.NTF_MASTER
	binary.NativeEndian.PutUint32(header[4:], uint32(index)) //nolint:gosec // Fixture interface index.
	binary.NativeEndian.PutUint16(header[8:], unix.NUD_NOARP)
	request := routeMessage(t, unix.RTM_NEWNEIGH, header, netlink.Attribute{Type: unix.NDA_LLADDR, Data: address})
	request.Header.Flags = netlink.Create | netlink.Exclusive

	_, err := conn.Execute(request)
	require.NoError(t, err)
}

func routeAddressFamily(address netip.Addr) byte {
	if address.Is4() {
		return unix.AF_INET
	}
	return unix.AF_INET6
}
