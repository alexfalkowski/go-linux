//go:build linux

package route

import (
	"encoding/binary"
	"math"
	"net/netip"
	"os"

	"github.com/alexfalkowski/go-linux/v2/netlink"
	"golang.org/x/sys/unix"
)

const (
	// RTA_NH_ID is absent from x/sys/unix; see Linux 7.0 include/uapi/linux/rtnetlink.h.
	routeNexthopIDAttribute = 30
	maxPathAttributeBytes   = math.MaxUint16 - unix.SizeofRtAttr
)

// NexthopFlags stores RTNH_F_* flags. Observations preserve unknown bits.
type NexthopFlags uint32

// OnLink treats a gateway as directly attached to the specified interface.
const OnLink NexthopFlags = unix.RTNH_F_ONLINK

// RouteNextHop describes one inline multipath entry.
type RouteNextHop struct {
	// Gateway is the attribute's actual IP family, including cross-family RTA_VIA.
	// An invalid address indicates a device-only path.
	Gateway netip.Addr
	// Attributes retains all nested attributes, including encapsulation.
	Attributes []netlink.Attribute
	// Index is the interface index from the path header.
	Index int
	// Flags preserves all received path flags.
	Flags NexthopFlags
	// Weight is the relative path weight from 1 through 256.
	Weight uint16
}

// NextHops decodes extended route path attributes. For a basic single path,
// read Route.Index and Route.Gateway. Returned attributes borrow Route.Attributes.
// A malformed extended path returns netlink.ErrMalformed and a zero RoutePaths.
func (r Route) NextHops() (RoutePaths, error) {
	family := ipFamily(r.Destination.Addr())
	var paths RoutePaths
	seen := make(map[uint16]bool)
	for _, attribute := range r.Attributes {
		id := attribute.ID()
		switch id {
		case unix.RTA_MULTIPATH, unix.RTA_VIA, routeNexthopIDAttribute:
			if seen[id] || attribute.Type&netlink.NetworkByteOrder != 0 {
				return RoutePaths{}, netlink.ErrMalformed
			}

			seen[id] = true

			if err := paths.decode(attribute, family); err != nil {
				return RoutePaths{}, err
			}
		}
	}
	return paths, nil
}

// RoutePaths contains the extended path information from an observed route.
type RoutePaths struct {
	// Via is a top-level RTA_VIA gateway with its own address family.
	Via netip.Addr
	// Multipath contains the RTA_MULTIPATH entries in kernel order. Linux
	// reports a single inline path as top-level attributes without its weight.
	// Linux can also report Multipath alongside NexthopID as a compatibility
	// view of the same object.
	Multipath []RouteNextHop
	// NexthopID identifies a referenced nexthop object, or zero when absent.
	NexthopID NexthopID
}

func (p *RoutePaths) decode(attribute netlink.Attribute, family Family) error {
	switch attribute.ID() {
	case unix.RTA_MULTIPATH:
		hops, err := parseRouteNextHops(attribute.Data, family)
		if err != nil {
			return err
		}

		p.Multipath = hops
	case unix.RTA_VIA:
		gateway, err := parseRouteVia(attribute.Data)
		if err != nil {
			return err
		}

		p.Via = gateway
	case routeNexthopIDAttribute:
		id, err := attribute.Uint32()
		if err != nil {
			return err
		}
		if id == 0 {
			return netlink.ErrMalformed
		}

		p.NexthopID = NexthopID(id)
	}
	return nil
}

// RoutePathConfig selects exactly one extended path form for a unicast route.
// Use it with a RouteConfig whose Index and Gateway are both unset.
type RoutePathConfig struct {
	// Multipath supplies inline next hops in the requested order.
	Multipath []RouteNextHopConfig
	// NexthopID references one existing nexthop object in the network namespace.
	NexthopID NexthopID
}

func (p RoutePathConfig) attribute(family Family) (netlink.Attribute, error) {
	if p.NexthopID != 0 && len(p.Multipath) == 0 {
		return scalar(routeNexthopIDAttribute, uint32(p.NexthopID)), nil
	}
	if p.NexthopID != 0 || len(p.Multipath) == 0 || len(p.Multipath) > maxPathAttributeBytes/unix.SizeofRtNexthop {
		return netlink.Attribute{}, os.ErrInvalid
	}

	var data []byte
	for _, path := range p.Multipath {
		var err error
		data, err = path.appendTo(data, family)
		if err != nil {
			return netlink.Attribute{}, err
		}
	}
	return netlink.Attribute{Type: unix.RTA_MULTIPATH, Data: data}, nil
}

// RouteNextHopConfig supplies a path for an inline multipath route.
type RouteNextHopConfig struct {
	// Gateway is unzoned. An IPv4 route accepts IPv4, IPv6 (RTA_VIA), or no
	// gateway. An IPv6 inline path requires an IPv6 gateway.
	Gateway netip.Addr
	// Index is the positive output interface index.
	Index int
	// Flags accepts OnLink for a path with a gateway.
	Flags NexthopFlags
	// Weight is from 1 through 256, with 1 denoting a unit weight.
	Weight uint16
}

func (p RouteNextHopConfig) appendTo(data []byte, family Family) ([]byte, error) {
	if !p.valid(family) {
		return nil, os.ErrInvalid
	}

	header := make([]byte, unix.SizeofRtNexthop)
	header[2] = byte(p.Flags)                                  //nolint:gosec // Only OnLink is accepted.
	header[3] = byte(p.Weight - 1)                             //nolint:gosec // Validated weight.
	binary.NativeEndian.PutUint32(header[4:], uint32(p.Index)) //nolint:gosec // Validated positive s32 index.
	if p.Gateway.IsValid() {
		attribute := netlink.Attribute{Type: unix.RTA_GATEWAY, Data: p.Gateway.AsSlice()}
		if ipFamily(p.Gateway) != family {
			attribute.Type = unix.RTA_VIA
			attribute.Data = append(binary.NativeEndian.AppendUint16(nil, uint16(IPv6)), attribute.Data...)
		}

		var err error
		header, err = appendAttributes(header, []netlink.Attribute{attribute})
		if err != nil {
			return nil, err
		}
	}

	if len(data)+len(header) > maxPathAttributeBytes {
		return nil, os.ErrInvalid
	}

	binary.NativeEndian.PutUint16(header, uint16(len(header))) //nolint:gosec // Size is bounded by the attribute limit.
	return append(data, header...), nil
}

func (p RouteNextHopConfig) valid(family Family) bool {
	validGateway := p.Gateway.Zone() == "" && (family == IPv4 || validIP(p.Gateway, IPv6))
	validFlags := p.Flags == 0 || (p.Flags == OnLink && p.Gateway.IsValid())
	validWeight := p.Weight > 0 && p.Weight <= 256
	return validIndex(p.Index) && validGateway && validFlags && validWeight
}

// AddRouteWithPaths exclusively creates a route with inline paths or a nexthop
// object reference. Route defaults and errno follow AddRoute.
func (c *Conn) AddRouteWithPaths(config RouteConfig, paths RoutePathConfig) error {
	return c.routeWithPaths(unix.RTM_NEWROUTE, netlink.Create|netlink.Exclusive, config, paths)
}

// ChangeRouteWithPaths replaces the kernel-selected route with the supplied path
// form, using REPLACE without CREATE. Identity and errno follow ChangeRoute.
// On failure, IPv6 inline multipath replacement can leave a partial change.
func (c *Conn) ChangeRouteWithPaths(config RouteConfig, paths RoutePathConfig) error {
	return c.routeWithPaths(unix.RTM_NEWROUTE, netlink.Replace, config, paths)
}

// DeleteRouteWithPaths adds inline next hops or a nexthop ID to the kernel's
// route deletion selectors. IPv4 compares installed paths in order, ignoring
// weights, flags, and extra requested paths. An omitted gateway is a wildcard.
// IPv6 attempts each requested inline path separately and can partly apply the
// request. It can remove a route with a nexthop object even when its interface
// and gateway differ from the request. Use NexthopID to require a match on a
// specific object.
func (c *Conn) DeleteRouteWithPaths(config RouteConfig, paths RoutePathConfig) error {
	return c.routeWithPaths(unix.RTM_DELROUTE, 0, config, paths)
}

func (c *Conn) routeWithPaths(kind uint16, flags netlink.Flags, config RouteConfig, paths RoutePathConfig) error {
	conflictingPath := config.Index != 0 || config.Gateway.IsValid()
	unsupportedType := config.Type != 0 && config.Type != Unicast
	if conflictingPath || unsupportedType {
		return os.ErrInvalid
	}

	attribute, err := paths.attribute(ipFamily(config.Destination.Addr()))
	if err != nil {
		return err
	}

	return c.route(kind, flags, config, []netlink.Attribute{attribute})
}

func parseRouteNextHops(data []byte, family Family) ([]RouteNextHop, error) {
	if len(data) == 0 {
		return nil, netlink.ErrMalformed
	}

	var paths []RouteNextHop
	for len(data) != 0 {
		if len(data) < unix.SizeofRtNexthop {
			return nil, netlink.ErrMalformed
		}

		size := int(binary.NativeEndian.Uint16(data))
		if size < unix.SizeofRtNexthop || size > len(data) {
			return nil, netlink.ErrMalformed
		}

		path, err := parseRouteNextHop(data[:size], family)
		if err != nil {
			return nil, err
		}

		paths = append(paths, path)
		if size == len(data) {
			break
		}

		aligned := (size + 3) &^ 3
		if aligned > len(data) {
			return nil, netlink.ErrMalformed
		}

		data = data[aligned:]
	}
	return paths, nil
}

func parseRouteNextHop(data []byte, family Family) (RouteNextHop, error) {
	index := int(binary.NativeEndian.Uint32(data[4:]))
	if !validOptionalIndex(index) {
		return RouteNextHop{}, netlink.ErrMalformed
	}

	attributes, err := nativeAttributes(data[unix.SizeofRtNexthop:], unix.RTA_GATEWAY, unix.RTA_VIA)
	if err != nil {
		return RouteNextHop{}, err
	}

	path := RouteNextHop{Index: index, Flags: NexthopFlags(data[2]), Weight: uint16(data[3]) + 1, Attributes: attributes}
	for _, attribute := range attributes {
		switch attribute.ID() {
		case unix.RTA_GATEWAY:
			if path.Gateway.IsValid() {
				return RouteNextHop{}, netlink.ErrMalformed
			}

			path.Gateway, err = parseIP(attribute.Data, family)
		case unix.RTA_VIA:
			if path.Gateway.IsValid() {
				return RouteNextHop{}, netlink.ErrMalformed
			}

			path.Gateway, err = parseRouteVia(attribute.Data)
		}
		if err != nil {
			return RouteNextHop{}, err
		}
	}
	return path, nil
}

func parseRouteVia(data []byte) (netip.Addr, error) {
	if len(data) < 2 {
		return netip.Addr{}, netlink.ErrMalformed
	}

	family := binary.NativeEndian.Uint16(data)
	switch family {
	case unix.AF_INET:
		return parseIP(data[2:], IPv4)
	case unix.AF_INET6:
		return parseIP(data[2:], IPv6)
	default:
		return netip.Addr{}, netlink.ErrMalformed
	}
}
