//go:build linux

package socket

import (
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// EnableUDPGRO enables coalesced reads on a borrowed socket. Use [ReceiveUDP]
// to distinguish ordinary datagrams from groups. The setting persists across reads.
func EnableUDPGRO(conn *net.UDPConn) error { return setUDPGRO(conn, optionEnabled) }

// DisableUDPGRO disables coalescing on a borrowed socket. Stop incoming traffic
// and drain queued messages with [ReceiveUDP] before disabling GRO. Otherwise,
// Linux can deliver a queued group without reporting its segment size.
func DisableUDPGRO(conn *net.UDPConn) error { return setUDPGRO(conn, optionDisabled) }

// SendUDPSegments sends payload as datagrams of size bytes with a possibly
// shorter final datagram. Use nil for dst on a connected socket.
// The socket is borrowed. A zero size or nil socket returns [os.ErrInvalid].
func SendUDPSegments(conn *net.UDPConn, payload []byte, size uint16, dst *net.UDPAddr) (int, error) {
	if conn == nil || size == 0 {
		return 0, os.ErrInvalid
	}
	control := make([]byte, unix.CmsgSpace(2))
	header := (*unix.Cmsghdr)(unsafe.Pointer(&control[0]))
	header.Level = unix.SOL_UDP
	header.Type = unix.UDP_SEGMENT
	header.SetLen(unix.CmsgLen(2))
	binary.NativeEndian.PutUint16(control[unix.CmsgLen(0):], size)
	n, _, err := conn.WriteMsgUDP(payload, control, dst)
	return n, err
}

// UDPMessage describes one receive into the caller's payload buffer.
type UDPMessage struct {
	// From is the sender's address and port.
	From netip.AddrPort
	// N counts the bytes copied into the payload buffer.
	N int
	// SegmentSize is the datagram size in bytes reported by GRO, or zero
	// when no size was reported. The final datagram may be shorter.
	SegmentSize int
	// Flags preserves Linux receive flags, including [Truncated] for lost
	// payload bytes and [ControlTruncated] for lost ancillary data.
	Flags MessageFlags
}

// NewUDPGROBuffer returns reusable scratch space for one UDP_GRO control message.
// Allocate more space if other ancillary options are enabled.
func NewUDPGROBuffer() []byte { return make([]byte, unix.CmsgSpace(4)) }

// ReceiveUDP reads from a borrowed socket using control as scratch space.
// Check [Truncated] and [ControlTruncated] even on success. Discard truncated
// messages before splitting payload[:N] by a nonzero SegmentSize.
// Keep GRO enabled while reading queued groups. See [DisableUDPGRO].
// A nil socket returns [os.ErrInvalid]. Other ancillary messages are ignored.
func ReceiveUDP(conn *net.UDPConn, payload, control []byte) (UDPMessage, error) {
	if conn == nil {
		return UDPMessage{}, os.ErrInvalid
	}
	n, count, flags, from, err := conn.ReadMsgUDPAddrPort(payload, control)
	if err != nil {
		return UDPMessage{}, err
	}
	msg := UDPMessage{From: from, N: n, Flags: MessageFlags(flags)}
	if msg.Flags&ControlTruncated != 0 {
		return msg, nil
	}
	size, err := udpSegmentSize(control[:count])
	if err != nil {
		return msg, err
	}
	msg.SegmentSize = size
	return msg, nil
}

func udpSegmentSize(control []byte) (int, error) {
	for len(control) != 0 {
		if len(control) < unix.CmsgLen(0) {
			return 0, unix.EINVAL
		}
		header, data, remaining, err := unix.ParseOneSocketControlMessage(control)
		if err != nil {
			return 0, err
		}
		if header.Level != unix.SOL_UDP || header.Type != unix.UDP_GRO {
			control = remaining
			continue
		}
		if len(data) != 4 {
			return 0, unix.EINVAL
		}
		size := binary.NativeEndian.Uint32(data)
		if size == 0 || size > 65535 {
			return 0, unix.EINVAL
		}
		return int(size), nil
	}
	return 0, nil
}

func setUDPGRO(conn *net.UDPConn, value int) error {
	if conn == nil {
		return os.ErrInvalid
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var optionErr error
	setOption := func(fd uintptr) {
		optionErr = unix.SetsockoptInt(int(fd), unix.SOL_UDP, unix.UDP_GRO, value)
	}
	err = raw.Control(setOption)
	if err != nil {
		return err
	}
	return optionErr
}
