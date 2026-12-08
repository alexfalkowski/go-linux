//go:build linux

package route

import (
	"encoding/binary"
	"net/netip"
	"os"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// RouteQuery describes a flow for a routing lookup in the connection's network
// namespace. Linux selects the routing table using that namespace's rules.
type RouteQuery struct {
	// Destination is the required unzoned IPv4 or IPv6 host address.
	Destination netip.Addr
	// Source optionally supplies an unzoned address of the destination's family.
	Source netip.Addr
	// UID optionally supplies the flow UID in the caller's user namespace.
	// Nil uses the kernel default for a local or incoming lookup.
	UID *uint32
	// InputIndex selects an incoming lookup. Zero selects a local output lookup.
	InputIndex int
	// OutputIndex constrains local output to this interface. Zero leaves it to
	// the kernel. InputIndex and OutputIndex cannot both be set.
	OutputIndex int
	// Mark is the flow mark. Zero is unmarked.
	Mark uint32
	// SourcePort optionally supplies the transport source port in host order.
	SourcePort uint16
	// DestinationPort optionally supplies the transport destination port in host order.
	DestinationPort uint16
	// IPProtocol is the numeric IP protocol. Zero leaves it to the kernel.
	// Nonzero ports require TCP or UDP.
	IPProtocol uint8
	// TOS supplies the IPv4 type of service or IPv6 traffic class.
	TOS uint8
}

func (q RouteQuery) validate(family Family) error {
	invalidDestination := !validIP(q.Destination, family)
	invalidSource := !validOptionalIP(q.Source, family)
	if invalidDestination || invalidSource || !q.validInterfaces() {
		return os.ErrInvalid
	}

	hasPorts := q.SourcePort != 0 || q.DestinationPort != 0
	portProtocol := q.IPProtocol == unix.IPPROTO_TCP || q.IPProtocol == unix.IPPROTO_UDP
	if hasPorts && !portProtocol {
		return os.ErrInvalid
	}
	return nil
}

func (q RouteQuery) validInterfaces() bool {
	conflictingInterfaces := q.InputIndex != 0 && q.OutputIndex != 0
	return !conflictingInterfaces && validOptionalIndex(q.InputIndex) && validOptionalIndex(q.OutputIndex)
}

func (q RouteQuery) attributes() []netlink.Attribute {
	attributes := []netlink.Attribute{{Type: unix.RTA_DST, Data: q.Destination.AsSlice()}}
	if q.Source.IsValid() {
		attributes = append(attributes, netlink.Attribute{Type: unix.RTA_SRC, Data: q.Source.AsSlice()})
	}
	if q.InputIndex != 0 {
		attributes = append(attributes, scalar(unix.RTA_IIF, uint32(q.InputIndex))) //nolint:gosec // Validated positive s32 index.
	}
	if q.OutputIndex != 0 {
		attributes = append(attributes, scalar(unix.RTA_OIF, uint32(q.OutputIndex))) //nolint:gosec // Validated positive s32 index.
	}
	if q.Mark != 0 {
		attributes = append(attributes, scalar(unix.RTA_MARK, q.Mark))
	}
	if q.UID != nil {
		attributes = append(attributes, scalar(unix.RTA_UID, *q.UID))
	}
	if q.IPProtocol != 0 {
		attributes = append(attributes, netlink.Attribute{Type: unix.RTA_IP_PROTO, Data: []byte{q.IPProtocol}})
	}
	if q.SourcePort != 0 {
		attributes = append(attributes, netlink.Attribute{Type: unix.RTA_SPORT, Data: binary.BigEndian.AppendUint16(nil, q.SourcePort)})
	}
	if q.DestinationPort != 0 {
		attributes = append(attributes, netlink.Attribute{Type: unix.RTA_DPORT, Data: binary.BigEndian.AppendUint16(nil, q.DestinationPort)})
	}
	return attributes
}

// RouteLookup is the resolved path for one flow. It contains the kernel's
// selected interface and next gateway, with no installed-route prefix identity.
type RouteLookup struct {
	// Destination is the host address requested by the query.
	Destination netip.Addr
	// Source is the source reported in the reply, if any.
	Source netip.Addr
	// PreferredSource is the kernel's preferred source, if reported separately.
	PreferredSource netip.Addr
	// Gateway is the resolved gateway, including a cross-family RTA_VIA gateway.
	// An invalid address means no gateway was reported.
	Gateway netip.Addr
	// Attributes retains the original lookup reply attributes.
	Attributes []netlink.Attribute
	// Index is the selected output interface, or zero when absent.
	Index int
	// InputIndex is the reported input interface, or zero when absent.
	InputIndex int
	// Table is the selected routing table, or zero if none was reported.
	Table Table
	// Flags preserves all received rtm_flags.
	Flags RouteFlags
	// Type is the route type reported by the kernel.
	Type RouteType
}

// LookupRoute resolves one flow using RTM_GETROUTE. Invalid queries match
// os.ErrInvalid before I/O. Lookup failures preserve the kernel errno.
func (c *Conn) LookupRoute(query RouteQuery) (RouteLookup, error) {
	record, err := c.lookupRoute(query, resolvedRouteReply)
	if err != nil {
		return RouteLookup{}, err
	}

	paths, err := record.NextHops()
	if err != nil {
		return RouteLookup{}, err
	}

	gateway := record.Gateway
	if paths.Via.IsValid() {
		gateway = paths.Via
	}
	return RouteLookup{
		Destination: query.Destination, Source: record.Source.Addr(), PreferredSource: record.PreferredSource,
		Gateway: gateway, Attributes: record.Attributes, Index: record.Index, InputIndex: record.InputIndex,
		Table: record.Table, Flags: record.Flags, Type: record.Type,
	}, nil
}

// MatchRoute asks Linux for the installed route that matches a flow using
// RTM_F_FIB_MATCH. The returned route can describe multiple paths. Use
// LookupRoute to obtain the resolved path. Errors return a zero Route.
func (c *Conn) MatchRoute(query RouteQuery) (Route, error) {
	return c.lookupRoute(query, installedRouteReply)
}

func (c *Conn) lookupRoute(query RouteQuery, mode routeReplyMode) (Route, error) {
	family := ipFamily(query.Destination)
	if err := query.validate(family); err != nil {
		return Route{}, err
	}

	var flags uint32
	if mode == installedRouteReply {
		flags |= unix.RTM_F_FIB_MATCH
	}
	if family == IPv4 {
		flags |= unix.RTM_F_LOOKUP_TABLE
	}
	data := make([]byte, unix.SizeofRtMsg)
	data[0], data[1], data[3] = byte(family), byte(query.Destination.BitLen()), query.TOS //nolint:gosec // A valid address has at most 128 bits.
	if query.Source.IsValid() {
		data[2] = data[1]
	}
	binary.NativeEndian.PutUint32(data[8:], flags)

	data, err := appendAttributes(data, query.attributes())
	if err != nil {
		return Route{}, err
	}

	reply, err := c.request(unix.RTM_GETROUTE, unix.RTM_NEWROUTE, data)
	if err != nil {
		return Route{}, err
	}
	if len(reply.Data) > 0 && Family(reply.Data[0]) != family {
		return Route{}, netlink.ErrUnexpectedReply
	}

	return parseRoute(reply, mode)
}
