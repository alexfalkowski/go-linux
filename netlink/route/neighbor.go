//go:build linux

package route

import (
	"encoding/binary"
	"math"
	"net"
	"net/netip"
	"os"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// NeighborState preserves the Linux NUD_* bits.
type NeighborState uint16

// NeighborNone means that no reachability state has been established.
const NeighborNone NeighborState = unix.NUD_NONE

// NeighborIncomplete means address resolution is in progress.
const NeighborIncomplete NeighborState = unix.NUD_INCOMPLETE

// NeighborReachable means reachability was recently confirmed.
const NeighborReachable NeighborState = unix.NUD_REACHABLE

// NeighborStale means reachability needs confirmation on subsequent use.
const NeighborStale NeighborState = unix.NUD_STALE

// NeighborDelay means the kernel is waiting before probing.
const NeighborDelay NeighborState = unix.NUD_DELAY

// NeighborProbe means the kernel is probing reachability.
const NeighborProbe NeighborState = unix.NUD_PROBE

// NeighborFailed means address resolution or reachability probing failed.
const NeighborFailed NeighborState = unix.NUD_FAILED

// NeighborNoARP suppresses address resolution and probing.
const NeighborNoARP NeighborState = unix.NUD_NOARP

// NeighborPermanent suppresses probing and garbage collection.
const NeighborPermanent NeighborState = unix.NUD_PERMANENT

// NeighborFlags preserves the eight-bit Linux NTF_* header flags.
type NeighborFlags uint8

// NeighborProxy identifies an observed proxy ARP or proxy NDP entry.
const NeighborProxy NeighborFlags = unix.NTF_PROXY

// NeighborExternalLearned marks an entry learned by an external controller.
const NeighborExternalLearned NeighborFlags = unix.NTF_EXT_LEARNED

// NeighborOffloaded indicates that a device has offloaded the entry.
const NeighborOffloaded NeighborFlags = unix.NTF_OFFLOADED

// NeighborRouter marks a neighboring router.
const NeighborRouter NeighborFlags = unix.NTF_ROUTER

const (
	// These Linux 7.0 neighbour.h attributes are absent from x/sys.
	neighborProtocol        = 12 // NDA_PROTOCOL
	neighborExtFlags        = 15 // NDA_FLAGS_EXT
	maxNeighborHardwareAddr = 32 // MAX_ADDR_LEN in the Linux netdevice UAPI
)

// ParseNeighbor decodes RTM_NEWNEIGH or RTM_DELNEIGH for IPv4 or IPv6.
// It also accepts records returned by a proxy neighbor query or dump.
// Returned attribute and hardware address bytes borrow message.Data.
// Malformed messages return a zero Neighbor and netlink.ErrMalformed.
func ParseNeighbor(message netlink.Message) (Neighbor, error) {
	wrongType := message.Header.Type != unix.RTM_NEWNEIGH && message.Header.Type != unix.RTM_DELNEIGH
	if wrongType || len(message.Data) < unix.SizeofNdMsg {
		return Neighbor{}, netlink.ErrMalformed
	}

	data := message.Data
	family := Family(data[0])
	index := binary.NativeEndian.Uint32(data[4:])
	flags := NeighborFlags(data[10])
	validNeighborIndex := index <= math.MaxInt32 && (index != 0 || flags&NeighborProxy != 0)
	if !family.valid() || !validNeighborIndex {
		return Neighbor{}, netlink.ErrMalformed
	}

	attributes, err := nativeAttributes(data[unix.SizeofNdMsg:], unix.NDA_DST, unix.NDA_LLADDR, neighborProtocol, neighborExtFlags)
	if err != nil {
		return Neighbor{}, err
	}

	neighbor := Neighbor{
		Index: int(index), Flags: flags, State: NeighborState(binary.NativeEndian.Uint16(data[8:])),
		Type: RouteType(data[11]), Attributes: attributes,
	}
	if err := neighbor.decodeAttributes(family); err != nil {
		return Neighbor{}, err
	}
	return neighbor, nil
}

// Neighbor is an IPv4 ARP or IPv6 NDP entry observed in a dump or notification.
type Neighbor struct {
	// Address is the unzoned protocol address of the neighbor.
	Address netip.Addr
	// HardwareAddr is the link-layer address, or nil if unreported.
	HardwareAddr net.HardwareAddr
	// Attributes preserves all attributes, including unknown and nested data.
	Attributes []netlink.Attribute
	// Index identifies the interface. A proxy entry can have index zero.
	Index int
	// ExtendedFlags preserves all NDA_FLAGS_EXT bits, or zero when absent.
	ExtendedFlags uint32
	// State preserves known and unknown reachability-state bits.
	State NeighborState
	// Flags preserves all fixed-header bits.
	Flags NeighborFlags
	// Type preserves the Linux RTN_* value from the fixed header.
	Type RouteType
	// Protocol identifies the installer, or zero when absent.
	Protocol Protocol
}

func (n *Neighbor) decodeAttributes(family Family) error {
	for _, attribute := range n.Attributes {
		var err error
		switch attribute.ID() {
		case unix.NDA_DST:
			n.Address, err = parseIP(attribute.Data, family)
		case unix.NDA_LLADDR:
			if len(attribute.Data) > maxNeighborHardwareAddr {
				return netlink.ErrMalformed
			}

			n.HardwareAddr = attribute.Data
		case neighborProtocol:
			n.Protocol, err = parseByte[Protocol](attribute.Data)
		case neighborExtFlags:
			n.ExtendedFlags, err = attribute.Uint32()
		}
		if err != nil {
			return err
		}
	}
	if !n.Address.IsValid() {
		return netlink.ErrMalformed
	}
	return nil
}

// NeighborConfig describes a regular neighbor entry to add or change.
type NeighborConfig struct {
	// Address selects an unzoned IPv4 or IPv6 neighbor.
	Address netip.Addr
	// HardwareAddr supplies the device-specific link-layer address.
	// An empty address omits the attribute and leaves resolution to Linux.
	HardwareAddr net.HardwareAddr
	// Index must identify a positive interface in the connection's namespace.
	Index int
	// State selects a single NUD_* state. Zero selects NeighborNone.
	State NeighborState
	// Flags accepts NeighborExternalLearned and NeighborRouter.
	Flags NeighborFlags
	// Protocol optionally identifies the installer. Zero omits the attribute.
	Protocol Protocol
}

// Neighbors dumps the ordinary neighbor cache for exactly one IP family in the
// connection's namespace. Failed or interrupted dumps return a nil slice.
func (c *Conn) Neighbors(family Family) ([]Neighbor, error) {
	if !family.valid() {
		return nil, os.ErrInvalid
	}

	header := make([]byte, unix.SizeofNdMsg)
	header[0] = byte(family)
	messages, err := c.dump(unix.RTM_GETNEIGH, header)
	if err != nil {
		return nil, err
	}

	return parseMessages(messages, func(message netlink.Message) (Neighbor, error) {
		if message.Header.Type != unix.RTM_NEWNEIGH || len(message.Data) == 0 || Family(message.Data[0]) != family {
			return Neighbor{}, netlink.ErrUnexpectedReply
		}

		return ParseNeighbor(message)
	})
}

// AddNeighbor requests exclusive creation for the address and interface.
// Existing entries produce the kernel's EEXIST. A failed update after creation
// can leave an entry in the cache.
func (c *Conn) AddNeighbor(config NeighborConfig) error {
	return c.setNeighbor(config, netlink.Create|netlink.Exclusive)
}

// ChangeNeighbor requests replacement of an existing neighbor. An absent
// entry produces ENOENT. Linux decides whether an omitted hardware address can
// be reused, and leaves an omitted protocol unchanged.
// Replacement can clear omitted router and externally learned flags, as well
// as managed and externally validated flags, which are observation-only here.
// A kernel rejection can still leave changes to flags or installer protocol.
func (c *Conn) ChangeNeighbor(config NeighborConfig) error {
	return c.setNeighbor(config, netlink.Replace)
}

// DeleteNeighbor asks Linux to remove a regular entry by its exact interface
// and unzoned protocol address. A missing entry produces ENOENT. An entry
// still in use can remain in the cache in the failed state.
func (c *Conn) DeleteNeighbor(index int, address netip.Addr) error {
	header, err := neighborHeader(index, address)
	if err != nil {
		return err
	}

	data, err := appendAttributes(header, []netlink.Attribute{{Type: unix.NDA_DST, Data: address.AsSlice()}})
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_DELNEIGH, 0, data)
}

func (c *Conn) setNeighbor(config NeighborConfig, flags netlink.Flags) error {
	header, err := neighborHeader(config.Index, config.Address)
	if err != nil {
		return err
	}

	switch config.State {
	case NeighborNone, NeighborIncomplete, NeighborReachable, NeighborStale, NeighborDelay,
		NeighborProbe, NeighborFailed, NeighborNoARP, NeighborPermanent:
	default:
		return os.ErrInvalid
	}
	if config.Flags&^(NeighborExternalLearned|NeighborRouter) != 0 || len(config.HardwareAddr) > maxNeighborHardwareAddr {
		return os.ErrInvalid
	}

	binary.NativeEndian.PutUint16(header[8:], uint16(config.State))
	header[10] = byte(config.Flags)
	attributes := []netlink.Attribute{{Type: unix.NDA_DST, Data: config.Address.AsSlice()}}
	if len(config.HardwareAddr) > 0 {
		attributes = append(attributes, netlink.Attribute{Type: unix.NDA_LLADDR, Data: config.HardwareAddr})
	}
	if config.Protocol != 0 {
		attributes = append(attributes, netlink.Attribute{Type: neighborProtocol, Data: []byte{byte(config.Protocol)}})
	}

	data, err := appendAttributes(header, attributes)
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_NEWNEIGH, flags, data)
}

func neighborHeader(index int, address netip.Addr) ([]byte, error) {
	hasUnzonedAddress := address.IsValid() && address.Zone() == ""
	if !validIndex(index) || !hasUnzonedAddress {
		return nil, os.ErrInvalid
	}

	header := make([]byte, unix.SizeofNdMsg)
	header[0] = byte(ipFamily(address))
	binary.NativeEndian.PutUint32(header[4:], uint32(index)) //nolint:gosec // Validated positive s32 index.
	return header, nil
}
