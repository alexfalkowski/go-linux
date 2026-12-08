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

// NexthopID identifies a kernel nexthop object within a network namespace.
type NexthopID uint32

// NexthopKind specifies how a nexthop object handles a route's traffic.
type NexthopKind uint8

// ForwardNexthop forwards via an interface and optional gateway.
const ForwardNexthop NexthopKind = 0

// BlackholeNexthop discards traffic for a route using the object.
const BlackholeNexthop NexthopKind = 1

// GroupNexthop distributes traffic among a set of nexthop objects.
const GroupNexthop NexthopKind = 2

// NexthopGroupType preserves the kernel's group algorithm.
type NexthopGroupType uint16

// HashThresholdGroup identifies weighted hash-threshold distribution.
const HashThresholdGroup NexthopGroupType = 0

// ResilientGroup identifies a group with persistent flow-assignment buckets.
const ResilientGroup NexthopGroupType = 1

// NexthopMember identifies one member of a nexthop group and its weight.
type NexthopMember struct {
	// ID identifies the referenced single nexthop object.
	ID NexthopID
	// Weight is relative to other members, from 1 through 65535.
	Weight uint16
}

// ParseNexthop decodes RTM_NEWNEXTHOP or RTM_DELNEXTHOP. It preserves group
// weights and the original attributes, whose bytes borrow message.Data.
func ParseNexthop(message netlink.Message) (Nexthop, error) {
	wrongType := message.Header.Type != unix.RTM_NEWNEXTHOP && message.Header.Type != unix.RTM_DELNEXTHOP
	shortHeader := len(message.Data) < unix.SizeofNhmsg
	if wrongType || shortHeader {
		return Nexthop{}, netlink.ErrMalformed
	}

	data := message.Data
	attributes, err := nativeAttributes(data[unix.SizeofNhmsg:],
		unix.NHA_ID, unix.NHA_GROUP, unix.NHA_GROUP_TYPE, unix.NHA_BLACKHOLE, unix.NHA_OIF, unix.NHA_GATEWAY)
	if err != nil {
		return Nexthop{}, err
	}

	record := Nexthop{
		Family: Family(data[0]), Scope: Scope(data[1]), Protocol: Protocol(data[2]),
		Flags: NexthopFlags(binary.NativeEndian.Uint32(data[4:])), Attributes: attributes,
	}
	for _, attribute := range attributes {
		if err := record.decode(attribute); err != nil {
			return Nexthop{}, err
		}
	}

	if !record.valid() {
		return Nexthop{}, netlink.ErrMalformed
	}
	if len(record.Members) != 0 {
		record.Kind = GroupNexthop
	}
	return record, nil
}

// Nexthop is an observed nexthop object. ID and references are local to the
// namespace. Opaque metadata remains available in Attributes.
type Nexthop struct {
	// Gateway has the object's Family. An invalid address means no gateway.
	Gateway netip.Addr
	// Members contains the observed group members in kernel order.
	Members []NexthopMember
	// Attributes retains all fields, including group settings and encapsulation.
	Attributes []netlink.Attribute
	// Index identifies the output interface, or zero when absent.
	Index int
	// ID is the nonzero object identifier.
	ID NexthopID
	// Flags preserves all RTNH_F_* bits.
	Flags NexthopFlags
	// GroupType is meaningful when Kind is GroupNexthop.
	GroupType NexthopGroupType
	// Family is zero for groups. Member families are available on their objects.
	Family Family
	// Scope is the observed scope, which Linux derives during installation.
	Scope Scope
	// Protocol identifies the object installer.
	Protocol Protocol
	// Kind describes the core forwarding, blackhole, or group form.
	Kind NexthopKind
}

func (n *Nexthop) decode(attribute netlink.Attribute) error {
	var err error
	switch attribute.ID() {
	case unix.NHA_ID:
		var id uint32
		id, err = attribute.Uint32()
		n.ID = NexthopID(id)
	case unix.NHA_OIF:
		var index uint32
		index, err = attribute.Uint32()
		if err != nil {
			return err
		}
		if !validIndex(int(index)) {
			return netlink.ErrMalformed
		}

		n.Index = int(index)
	case unix.NHA_GATEWAY:
		n.Gateway, err = parseIP(attribute.Data, n.Family)
	case unix.NHA_BLACKHOLE:
		if len(attribute.Data) != 0 {
			return netlink.ErrMalformed
		}

		n.Kind = BlackholeNexthop
	case unix.NHA_GROUP:
		n.Members, err = parseNexthopMembers(attribute.Data)
	case unix.NHA_GROUP_TYPE:
		var kind uint16
		kind, err = attribute.Uint16()
		n.GroupType = NexthopGroupType(kind)
	}
	return err
}

func (n *Nexthop) valid() bool {
	if n.ID == 0 {
		return false
	}

	hasForwardingPath := n.Index != 0 || n.Gateway.IsValid()
	if len(n.Members) != 0 {
		return n.Family == 0 && n.Kind != BlackholeNexthop && !hasForwardingPath
	}
	return n.Kind != BlackholeNexthop || !hasForwardingPath
}

// NexthopConfig configures a single forwarding or blackhole object, or a
// hash-threshold group. Nexthop objects can be shared by several routes.
type NexthopConfig struct {
	// Gateway optionally supplies an unzoned, same-family forwarding gateway.
	Gateway netip.Addr
	// Members supplies unique, existing member IDs for GroupNexthop.
	Members []NexthopMember
	// Index must be positive for ForwardNexthop and zero for other kinds.
	Index int
	// ID is explicit and must be nonzero for creation and replacement.
	ID NexthopID
	// Flags accepts OnLink for a forwarding object with a gateway.
	Flags NexthopFlags
	// Family must be IPv4 or IPv6 for single objects and zero for groups.
	Family Family
	// Protocol identifies the installer. Zero leaves it unspecified.
	Protocol Protocol
	// Kind chooses a forwarding object (zero), blackhole object, or group.
	Kind NexthopKind
}

func (c NexthopConfig) valid() bool {
	if c.Kind == ForwardNexthop {
		return c.validForwarding()
	}
	if c.Index != 0 || c.Gateway.IsValid() || c.Flags != 0 {
		return false
	}

	switch c.Kind {
	case BlackholeNexthop:
		return c.Family.valid() && len(c.Members) == 0
	case GroupNexthop:
		return c.Family == 0 && len(c.Members) != 0
	default:
		return false
	}
}

func (c NexthopConfig) validForwarding() bool {
	validFlags := c.Flags == 0 || (c.Flags == OnLink && c.Gateway.IsValid())
	validGateway := validOptionalIP(c.Gateway, c.Family)
	return c.Family.valid() && validIndex(c.Index) && len(c.Members) == 0 && validFlags && validGateway
}

// Nexthop gets one nexthop object by ID. A completed missing-object reply
// preserves ENOENT. A zero ID matches os.ErrInvalid before I/O.
func (c *Conn) Nexthop(id NexthopID) (Nexthop, error) {
	data, err := nexthopIDRequest(id)
	if err != nil {
		return Nexthop{}, err
	}

	reply, err := c.request(unix.RTM_GETNEXTHOP, unix.RTM_NEWNEXTHOP, data)
	if err != nil {
		return Nexthop{}, err
	}

	record, err := ParseNexthop(reply)
	if err != nil {
		return Nexthop{}, err
	}
	if record.ID != id {
		return Nexthop{}, netlink.ErrUnexpectedReply
	}
	return record, nil
}

// Nexthops dumps nexthop objects across IP families, including groups. An
// interrupted exchange or a malformed reply returns nil without partial results.
func (c *Conn) Nexthops() ([]Nexthop, error) {
	messages, err := c.dump(unix.RTM_GETNEXTHOP, make([]byte, unix.SizeofNhmsg))
	if err != nil {
		return nil, err
	}

	return parseMessages(messages, func(message netlink.Message) (Nexthop, error) {
		if message.Header.Type != unix.RTM_NEWNEXTHOP {
			return Nexthop{}, netlink.ErrUnexpectedReply
		}

		return ParseNexthop(message)
	})
}

// AddNexthop exclusively creates the supplied ID. Existing IDs typically
// match EEXIST. Invalid inputs match os.ErrInvalid before I/O.
func (c *Conn) AddNexthop(config NexthopConfig) error {
	return c.setNexthop(netlink.Create|netlink.Exclusive, config)
}

// ChangeNexthop replaces an existing object by ID without changing its identity.
// A missing ID matches ENOENT once the configuration passes kernel validation.
// Existing routes and group members can continue to reference the replaced object.
func (c *Conn) ChangeNexthop(config NexthopConfig) error {
	return c.setNexthop(netlink.Replace, config)
}

// DeleteNexthop removes the object by ID. Linux can remove dependent routes
// and change or remove dependent groups. A missing object matches ENOENT.
func (c *Conn) DeleteNexthop(id NexthopID) error {
	data, err := nexthopIDRequest(id)
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_DELNEXTHOP, 0, data)
}

func (c *Conn) setNexthop(flags netlink.Flags, config NexthopConfig) error {
	if config.ID == 0 || !config.valid() {
		return os.ErrInvalid
	}

	header := make([]byte, unix.SizeofNhmsg)
	header[0], header[2] = byte(config.Family), byte(config.Protocol)
	binary.NativeEndian.PutUint32(header[4:], uint32(config.Flags))

	attributes := []netlink.Attribute{scalar(unix.NHA_ID, uint32(config.ID))}
	switch config.Kind {
	case ForwardNexthop:
		attributes = append(attributes, scalar(unix.NHA_OIF, uint32(config.Index))) //nolint:gosec // Validated positive s32 index.
		if config.Gateway.IsValid() {
			attributes = append(attributes, netlink.Attribute{Type: unix.NHA_GATEWAY, Data: config.Gateway.AsSlice()})
		}
	case BlackholeNexthop:
		attributes = append(attributes, netlink.Attribute{Type: unix.NHA_BLACKHOLE})
	case GroupNexthop:
		group, err := nexthopGroupAttribute(config.Members, config.ID)
		if err != nil {
			return err
		}

		attributes = append(attributes, group)
	}

	data, err := appendAttributes(header, attributes)
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_NEWNEXTHOP, flags, data)
}

func parseNexthopMembers(data []byte) ([]NexthopMember, error) {
	if len(data) == 0 || len(data)%unix.SizeofNexthopGrp != 0 {
		return nil, netlink.ErrMalformed
	}

	members := make([]NexthopMember, 0, len(data)/unix.SizeofNexthopGrp)
	for offset := 0; offset < len(data); offset += unix.SizeofNexthopGrp {
		entry := data[offset : offset+unix.SizeofNexthopGrp]
		id := NexthopID(binary.NativeEndian.Uint32(entry))
		// The two weight bytes are separately defined fields, low then high.
		encodedWeight := uint16(entry[4]) | uint16(entry[5])<<8
		if id == 0 || encodedWeight == math.MaxUint16 {
			return nil, netlink.ErrMalformed
		}

		members = append(members, NexthopMember{ID: id, Weight: encodedWeight + 1})
	}
	return members, nil
}

func nexthopGroupAttribute(members []NexthopMember, groupID NexthopID) (netlink.Attribute, error) {
	if len(members) > maxPathAttributeBytes/unix.SizeofNexthopGrp {
		return netlink.Attribute{}, os.ErrInvalid
	}

	seen := make(map[NexthopID]bool, len(members))
	data := make([]byte, len(members)*unix.SizeofNexthopGrp)
	for i, member := range members {
		if member.ID == 0 || member.ID == groupID || member.Weight == 0 || seen[member.ID] {
			return netlink.Attribute{}, os.ErrInvalid
		}

		seen[member.ID] = true

		entry := data[i*unix.SizeofNexthopGrp:]
		binary.NativeEndian.PutUint32(entry, uint32(member.ID))
		weight := member.Weight - 1
		entry[4], entry[5] = byte(weight&0xff), byte(weight>>8)
	}
	return netlink.Attribute{Type: unix.NHA_GROUP, Data: data}, nil
}

func nexthopIDRequest(id NexthopID) ([]byte, error) {
	if id == 0 {
		return nil, os.ErrInvalid
	}

	return appendAttributes(make([]byte, unix.SizeofNhmsg), []netlink.Attribute{scalar(unix.NHA_ID, uint32(id))})
}
