//go:build linux

package route

import (
	"encoding/binary"
	"net"
	"os"
	"strings"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// LinkFlags preserves Linux IFF_* bits, rather than net.Flags' different values.
type LinkFlags uint32

// Up is the administrative IFF_UP bit.
const Up LinkFlags = unix.IFF_UP

// Broadcast indicates broadcast support (IFF_BROADCAST).
const Broadcast LinkFlags = unix.IFF_BROADCAST

// Loopback identifies a loopback device (IFF_LOOPBACK).
const Loopback LinkFlags = unix.IFF_LOOPBACK

// PointToPoint identifies a point-to-point device (IFF_POINTOPOINT).
const PointToPoint LinkFlags = unix.IFF_POINTOPOINT

// Running reports operational resources (IFF_RUNNING).
const Running LinkFlags = unix.IFF_RUNNING

// NoARP disables address resolution (IFF_NOARP).
const NoARP LinkFlags = unix.IFF_NOARP

// Promiscuous requests promiscuous reception (IFF_PROMISC).
const Promiscuous LinkFlags = unix.IFF_PROMISC

// AllMulticast requests all multicast reception (IFF_ALLMULTI).
const AllMulticast LinkFlags = unix.IFF_ALLMULTI

// Multicast indicates multicast support (IFF_MULTICAST).
const Multicast LinkFlags = unix.IFF_MULTICAST

// LowerUp reports the driver's carrier state (IFF_LOWER_UP).
const LowerUp LinkFlags = unix.IFF_LOWER_UP

// LinkKind selects a supported virtual link creation mechanism.
type LinkKind string

// Dummy creates a software dummy device. It may require the dummy kernel module.
const Dummy LinkKind = "dummy"

// Bridge creates a Linux Ethernet bridge with kernel defaults.
const Bridge LinkKind = "bridge"

// ParseLink decodes RTM_NEWLINK or RTM_DELLINK. Fixed fields and all attributes
// are preserved; interpreted singleton fields must have valid widths/strings.
// Unknown link kinds are retained. Malformed input matches netlink.ErrMalformed
// and returns no record. Attribute and hardware-address bytes borrow message.Data.
func ParseLink(message netlink.Message) (Link, error) {
	wrongType := message.Header.Type != unix.RTM_NEWLINK && message.Header.Type != unix.RTM_DELLINK
	shortHeader := len(message.Data) < unix.SizeofIfInfomsg
	if wrongType || shortHeader {
		return Link{}, netlink.ErrMalformed
	}

	data := message.Data
	attributes, err := nativeAttributes(data[unix.SizeofIfInfomsg:], unix.IFLA_IFNAME, unix.IFLA_MTU, unix.IFLA_ADDRESS, unix.IFLA_LINKINFO, unix.IFLA_MASTER)
	if err != nil {
		return Link{}, err
	}

	index := int32(binary.NativeEndian.Uint32(data[4:])) //nolint:gosec // ifi_index is a signed Linux s32.
	if index <= 0 {
		return Link{}, netlink.ErrMalformed
	}

	link := Link{
		Index: int(index), Family: data[0], HardwareType: binary.NativeEndian.Uint16(data[2:]),
		Flags: LinkFlags(binary.NativeEndian.Uint32(data[8:])), Change: LinkFlags(binary.NativeEndian.Uint32(data[12:])), Attributes: attributes,
	}
	if err := link.decodeAttributes(); err != nil {
		return Link{}, err
	}
	return link, nil
}

// Link is an observed Linux interface. Index can be reused after deletion.
type Link struct {
	// Name is IFLA_IFNAME, or empty when absent from the message.
	Name string
	// Kind is IFLA_INFO_KIND, or empty for devices without link-kind metadata.
	Kind string
	// HardwareAddr is the variable-length IFLA_ADDRESS, not necessarily Ethernet.
	HardwareAddr net.HardwareAddr
	// Attributes retains all attributes, including unknown IDs and nested data.
	Attributes []netlink.Attribute
	// Index is the positive Linux interface index.
	Index int
	// MasterIndex is the master interface index in the same namespace, or zero
	// when the message does not report a master.
	MasterIndex int
	// MTU is IFLA_MTU in bytes, or zero when absent.
	MTU uint32
	// Flags preserves all ifi_flags bits, including unknown bits.
	Flags LinkFlags
	// Change preserves the ifi_change mask supplied in this observation.
	Change LinkFlags
	// HardwareType preserves the ARPHRD_* interface type.
	HardwareType uint16
	// Family preserves ifi_family; ordinary link dumps request AF_UNSPEC.
	Family uint8
}

func (l *Link) decodeAttributes() error {
	for _, attribute := range l.Attributes {
		if err := l.decodeAttribute(attribute); err != nil {
			return err
		}
	}
	return nil
}

func (l *Link) decodeAttribute(attribute netlink.Attribute) error {
	var err error
	switch attribute.ID() {
	case unix.IFLA_IFNAME:
		l.Name, err = attribute.String()
		if err != nil {
			return err
		} else if !validName(l.Name) {
			return netlink.ErrMalformed
		}
	case unix.IFLA_MTU:
		l.MTU, err = attribute.Uint32()
	case unix.IFLA_ADDRESS:
		l.HardwareAddr = net.HardwareAddr(attribute.Data)
	case unix.IFLA_LINKINFO:
		l.Kind, err = parseLinkKind(attribute.Data)
	case unix.IFLA_MASTER:
		master, err := attribute.Uint32()
		if err != nil {
			return err
		} else if !validIndex(int(master)) {
			return netlink.ErrMalformed
		}
		l.MasterIndex = int(master)
	}
	return err
}

// LinkChange changes selected link properties. Zero fields leave properties
// untouched, except Flags is applied wherever Change has a bit set.
type LinkChange struct {
	// Name renames the device; empty leaves its name unchanged.
	Name string
	// MTU sets the MTU in bytes; zero leaves it unchanged.
	MTU uint32
	// Flags supplies the values selected by Change; other bits must be zero.
	Flags LinkFlags
	// Change selects Up, NoARP, Promiscuous, AllMulticast, or Multicast bits.
	Change LinkFlags
}

// VethConfig names the two ends of a new virtual Ethernet pair.
type VethConfig struct {
	// Name identifies the first endpoint in the connection's network namespace.
	Name string
	// PeerName identifies the other endpoint in its network namespace.
	PeerName string
}

// Links lists interfaces with RTM_GETLINK. Errors, interrupted dumps, or malformed
// records return nil, never a partial list. Results are not an atomic snapshot.
func (c *Conn) Links() ([]Link, error) {
	messages, err := c.dump(unix.RTM_GETLINK, make([]byte, unix.SizeofIfInfomsg))
	if err != nil {
		return nil, err
	}

	return parseMessages(messages, func(message netlink.Message) (Link, error) {
		if message.Header.Type != unix.RTM_NEWLINK {
			return Link{}, netlink.ErrUnexpectedReply
		}

		return ParseLink(message)
	})
}

// AddLink creates a named Dummy or Bridge using RTM_NEWLINK with CREATE|EXCL.
// Other kinds, invalid names, or names above 15 bytes match os.ErrInvalid.
// The kernel assigns the index; list Links to observe it. No local resource is
// returned, and an ambiguous exchange error cannot establish whether it exists.
func (c *Conn) AddLink(name string, kind LinkKind) error {
	if !validName(name) || (kind != Dummy && kind != Bridge) {
		return os.ErrInvalid
	}

	return c.addLink(name, kind, nil)
}

// AddVeth creates both endpoints in the connection's network namespace with
// one exclusive create request. Names must be distinct, literal interface
// names of at most 15 bytes. List Links to obtain the assigned indices.
// Deleting either endpoint deletes the pair, including a peer moved elsewhere.
// Closing the connection leaves the pair in place.
func (c *Conn) AddVeth(config VethConfig) error {
	if !config.validNames() || config.Name == config.PeerName {
		return os.ErrInvalid
	}

	return c.addVeth(config)
}

// ChangeLink applies RTM_NEWLINK to an existing positive index. Invalid indices,
// names, unsupported mask bits, or Flags outside Change match os.ErrInvalid
// before I/O. Multiple properties are not a transaction; a kernel error may
// follow a partial change. Linux determines device-specific restrictions.
func (c *Conn) ChangeLink(index int, change LinkChange) error {
	const supported = Up | NoARP | Promiscuous | AllMulticast | Multicast
	invalidIndex := !validIndex(index)
	invalidName := change.Name != "" && !validName(change.Name)
	unknownFlags := change.Change & ^supported != 0
	unselectedFlags := change.Flags & ^change.Change != 0
	if invalidIndex || invalidName || unknownFlags || unselectedFlags {
		return os.ErrInvalid
	}

	data := indexedLinkHeader(index)
	binary.NativeEndian.PutUint32(data[8:], uint32(change.Flags))
	binary.NativeEndian.PutUint32(data[12:], uint32(change.Change))

	var attributes []netlink.Attribute
	if change.Name != "" {
		attributes = append(attributes, netlink.Attribute{Type: unix.IFLA_IFNAME, Data: append([]byte(change.Name), 0)})
	}
	if change.MTU != 0 {
		attributes = append(attributes, scalar(unix.IFLA_MTU, change.MTU))
	}

	data, err := appendAttributes(data, attributes)
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_NEWLINK, 0, data)
}

// SetLinkMaster attaches a link to a master such as a bridge. Both indices
// must be positive, distinct, and relative to this connection's namespace.
// Linux may detach the old master before rejecting the new one.
func (c *Conn) SetLinkMaster(index, masterIndex int) error {
	validIndices := validIndex(index) && validIndex(masterIndex)
	if !validIndices || index == masterIndex {
		return os.ErrInvalid
	}

	return c.setLinkMaster(index, masterIndex)
}

// ClearLinkMaster detaches a link from its current master. An already detached
// link is accepted. The index must be positive and relative to this connection.
func (c *Conn) ClearLinkMaster(index int) error {
	if !validIndex(index) {
		return os.ErrInvalid
	}

	return c.setLinkMaster(index, 0)
}

// DeleteLink removes a positive interface index with RTM_DELLINK. Invalid
// indices match os.ErrInvalid before I/O; the kernel decides removability.
// Associated addresses and routes may be removed. Deleting a veth endpoint
// deletes its peer, and deleting a bridge detaches its ports.
func (c *Conn) DeleteLink(index int) error {
	if !validIndex(index) {
		return os.ErrInvalid
	}

	return c.execute(unix.RTM_DELLINK, 0, indexedLinkHeader(index))
}

func (c *Conn) addVeth(config VethConfig, peerAttributes ...netlink.Attribute) error {
	attributes := make([]netlink.Attribute, 1, 1+len(peerAttributes))
	attributes[0] = netlink.Attribute{Type: unix.IFLA_IFNAME, Data: append([]byte(config.PeerName), 0)}
	attributes = append(attributes, peerAttributes...)
	peer, err := appendAttributes(make([]byte, unix.SizeofIfInfomsg), attributes)
	if err != nil {
		return err
	}

	const vethInfoPeer = 1 // VETH_INFO_PEER in linux/veth.h, absent from x/sys/unix.
	data, err := netlink.MarshalAttributes([]netlink.Attribute{{Type: vethInfoPeer, Data: peer}})
	if err != nil {
		return err
	}

	return c.addLink(config.Name, "veth", data)
}

func (c *Conn) addLink(name string, kind LinkKind, linkData []byte) error {
	infoAttributes := []netlink.Attribute{{Type: unix.IFLA_INFO_KIND, Data: append([]byte(kind), 0)}}
	if linkData != nil {
		infoAttributes = append(infoAttributes, netlink.Attribute{Type: unix.IFLA_INFO_DATA | netlink.Nested, Data: linkData})
	}
	info, err := netlink.MarshalAttributes(infoAttributes)
	if err != nil {
		return err
	}

	data, err := appendAttributes(make([]byte, unix.SizeofIfInfomsg), []netlink.Attribute{
		{Type: unix.IFLA_IFNAME, Data: append([]byte(name), 0)},
		{Type: unix.IFLA_LINKINFO | netlink.Nested, Data: info},
	})
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_NEWLINK, netlink.Create|netlink.Exclusive, data)
}

func (c *Conn) setLinkMaster(index, masterIndex int) error {
	data, err := appendAttributes(indexedLinkHeader(index), []netlink.Attribute{
		scalar(unix.IFLA_MASTER, uint32(masterIndex)), //nolint:gosec // A validated positive s32 index or zero for detach.
	})
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_SETLINK, 0, data)
}

func indexedLinkHeader(index int) []byte {
	data := make([]byte, unix.SizeofIfInfomsg)
	binary.NativeEndian.PutUint32(data[4:], uint32(index)) //nolint:gosec // Validated positive s32 index.
	return data
}

func (v VethConfig) validNames() bool {
	return validLiteralName(v.Name) && validLiteralName(v.PeerName)
}

func validLiteralName(name string) bool {
	return validName(name) && !strings.ContainsRune(name, '%')
}

func parseLinkKind(data []byte) (string, error) {
	attributes, err := nativeAttributes(data, unix.IFLA_INFO_KIND)
	if err != nil {
		return "", err
	}

	for _, attribute := range attributes {
		if attribute.ID() == unix.IFLA_INFO_KIND {
			return attribute.String()
		}
	}
	return "", nil
}

// Linux 7.4 include/uapi/linux/if_link.h.
const iflaPacingOffload = 70

// PacingMode controls hardware packet pacing for the interface.
type PacingMode uint32

// PacingDisabled leaves pacing to software.
const PacingDisabled PacingMode = 0

// PacingEnabled requests hardware pacing on a capable device.
const PacingEnabled PacingMode = 1

// PacingOffload reports the link's IFLA_PACING_OFFLOAD mode and its presence.
// A missing attribute leaves the mode unknown. Invalid encodings match netlink.ErrMalformed.
func (l Link) PacingOffload() (PacingMode, bool, error) {
	var mode PacingMode
	var found bool
	for _, attr := range l.Attributes {
		if attr.ID() != iflaPacingOffload {
			continue
		}
		if found || attr.Type != iflaPacingOffload {
			return 0, false, netlink.ErrMalformed
		}
		value, err := attr.Uint32()
		if err != nil {
			return 0, false, err
		}
		mode = PacingMode(value)
		found = true
	}
	return mode, found, nil
}

// SetPacingOffload sets hardware packet pacing on one link using RTM_SETLINK.
// Linux 7.4 rejects enablement on unsupported devices with EOPNOTSUPP.
// Older kernels can ignore unknown attributes. Read Links to confirm the mode.
func (c *Conn) SetPacingOffload(index int, mode PacingMode) error {
	if !validIndex(index) || mode > PacingEnabled {
		return os.ErrInvalid
	}
	attrs := []netlink.Attribute{scalar(iflaPacingOffload, uint32(mode))}
	data, err := appendAttributes(indexedLinkHeader(index), attrs)
	if err != nil {
		return err
	}
	return c.execute(unix.RTM_SETLINK, 0, data)
}
