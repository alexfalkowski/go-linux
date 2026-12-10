//go:build linux

package sockdiag

import (
	"encoding/binary"
	"net/netip"
	"os"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// https://github.com/torvalds/linux/blob/master/include/uapi/linux/inet_diag.h
const (
	inetDiagRequestSize = 56
	inetDiagRecordSize  = 72
)

// Family selects the kernel address family for a TCP dump.
type Family uint8

// IPv4 selects AF_INET sockets.
const IPv4 Family = unix.AF_INET

// IPv6 selects AF_INET6 sockets, including IPv4-mapped IPv6 endpoints.
const IPv6 Family = unix.AF_INET6

// State identifies a Linux TCP state. Records preserve unknown kernel values.
// The named states can be passed to TCP to select records in the kernel.
type State uint8

// Established identifies a connection with a completed handshake.
const Established State = 1

// SYNSent identifies a connection awaiting a reply to its initial SYN.
const SYNSent State = 2

// SYNReceived identifies a connection awaiting the handshake's final ACK.
const SYNReceived State = 3

// FINWait1 identifies a connection awaiting acknowledgement of its local FIN.
const FINWait1 State = 4

// FINWait2 identifies a connection whose local FIN was acknowledged and which awaits the peer's FIN.
const FINWait2 State = 5

// TimeWait identifies a connection retained temporarily after both ends closed.
const TimeWait State = 6

// Closed identifies the kernel's TCP_CLOSE state.
const Closed State = 7

// CloseWait identifies a connection whose peer has closed its sending side.
const CloseWait State = 8

// LastACK identifies a connection awaiting acknowledgement of its final FIN.
const LastACK State = 9

// Listen identifies a socket accepting incoming connections.
const Listen State = 10

// Closing identifies a simultaneous close awaiting acknowledgement of the local FIN.
const Closing State = 11

// BoundInactive selects sockets bound without listening or connecting. Linux
// reports these records with State set to Closed.
const BoundInactive State = 13

// TCPSocket is a value observed during a TCP dump. It holds no reference to the
// observed socket. Addresses contain numeric IPs without zone names.
type TCPSocket struct {
	// Local is the socket's local address and port.
	Local netip.AddrPort
	// Remote is the peer's address and port. A listener has an unspecified
	// address in its family and port zero.
	Remote netip.AddrPort
	// ReceiveQueue holds pending accepts for a listener and queued receive
	// bytes for an established connection.
	ReceiveQueue uint32
	// SendQueue holds the maximum accept backlog for a listener and queued
	// send bytes, including unacknowledged bytes, for an established connection.
	SendQueue uint32
	// State is the TCP state Linux reported for the socket.
	State State
}

// TCP lists one family's TCP sockets in the connection's opening namespace.
// With no states, the query requests all states. Linux applies the filter and
// supplies the reported state. For example, BoundInactive can return Closed.
// Invalid families and unknown input states match os.ErrInvalid before I/O.
//
// TCP returns a nil slice when no records match or an error occurs. Dump
// errors, including netlink.ErrDumpInterrupted, retain their identity.
// Malformed payloads match netlink.ErrMalformed and unexpected reply types or
// families match netlink.ErrUnexpectedReply. A payload error after a complete
// exchange leaves the connection usable. Incomplete exchanges follow
// [netlink.Conn.Dump]'s close rules.
func (c *Conn) TCP(family Family, states ...State) ([]TCPSocket, error) {
	if family != IPv4 && family != IPv6 {
		return nil, os.ErrInvalid
	}
	mask, err := stateMask(states)
	if err != nil {
		return nil, err
	}
	if c.conn == nil {
		return nil, os.ErrInvalid
	}

	data := make([]byte, inetDiagRequestSize)
	data[0], data[1] = byte(family), unix.IPPROTO_TCP
	binary.NativeEndian.PutUint32(data[4:8], mask)
	request := netlink.Message{Header: netlink.Header{Type: unix.SOCK_DIAG_BY_FAMILY}, Data: data}
	response, err := c.conn.Dump(request)
	if err != nil {
		return nil, err
	}

	return decodeTCPRecords(family, response.Messages)
}

func stateMask(states []State) (uint32, error) {
	if len(states) == 0 {
		return ^uint32(0), nil
	}

	var mask uint32
	for _, state := range states {
		standardState := state >= Established && state <= Closing
		if !standardState && state != BoundInactive {
			return 0, os.ErrInvalid
		}
		mask |= 1 << state
	}
	return mask, nil
}

func decodeTCPRecords(family Family, messages []netlink.Message) ([]TCPSocket, error) {
	if len(messages) == 0 {
		return nil, nil
	}

	sockets := make([]TCPSocket, len(messages))
	for i, message := range messages {
		entry, err := decodeTCPRecord(family, message)
		if err != nil {
			return nil, err
		}
		sockets[i] = entry
	}
	return sockets, nil
}

func decodeTCPRecord(family Family, message netlink.Message) (TCPSocket, error) {
	if message.Header.Type != unix.SOCK_DIAG_BY_FAMILY {
		return TCPSocket{}, netlink.ErrUnexpectedReply
	}
	data := message.Data
	if len(data) < inetDiagRecordSize {
		return TCPSocket{}, netlink.ErrMalformed
	}
	if Family(data[0]) != family {
		return TCPSocket{}, netlink.ErrUnexpectedReply
	}
	if _, err := netlink.UnmarshalAttributes(data[inetDiagRecordSize:]); err != nil {
		return TCPSocket{}, err
	}

	return TCPSocket{
		Local:        tcpEndpoint(family, data[8:24], data[4:6]),
		Remote:       tcpEndpoint(family, data[24:40], data[6:8]),
		ReceiveQueue: binary.NativeEndian.Uint32(data[56:60]),
		SendQueue:    binary.NativeEndian.Uint32(data[60:64]),
		State:        State(data[1]),
	}, nil
}

func tcpEndpoint(family Family, address, port []byte) netip.AddrPort {
	number := binary.BigEndian.Uint16(port)
	if family == IPv4 {
		return netip.AddrPortFrom(netip.AddrFrom4([4]byte(address[:4])), number)
	}
	return netip.AddrPortFrom(netip.AddrFrom16([16]byte(address)), number)
}
