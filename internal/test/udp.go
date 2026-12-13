//go:build linux

package test

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	// UDPPayloadTruncated reports that the UDP receive buffer discarded bytes.
	UDPPayloadTruncated = unix.MSG_TRUNC
	// UDPControlTruncated reports that the receive control buffer discarded metadata.
	UDPControlTruncated = unix.MSG_CTRUNC
)

// LoopbackUDP connects an IPv4 sender to a test-owned loopback receiver.
// Both sockets have cleanup and a five-second I/O deadline.
func LoopbackUDP(tb testing.TB) (*net.UDPConn, *net.UDPConn) {
	tb.Helper()
	receiver := ListenUDP(tb, netip.AddrFrom4([4]byte{127, 0, 0, 1}))
	address, ok := receiver.LocalAddr().(*net.UDPAddr)
	require.True(tb, ok, "the bound address must be UDP")
	sender, err := net.DialUDP("udp4", nil, address)
	require.NoError(tb, err)
	Cleanup(tb, sender)
	require.NoError(tb, sender.SetDeadline(time.Now().Add(5*time.Second)))
	return sender, receiver
}

// EnableUDPGRO enables coalesced receives on a borrowed UDP socket.
func EnableUDPGRO(conn *net.UDPConn) error {
	return setUDPSocketOption(conn, unix.SOL_UDP, unix.UDP_GRO, 1)
}

// DisableUDPChecksums enables SO_NO_CHECK on an IPv4 sender. Linux rejects
// UDP segmentation in this configuration but permits ordinary datagrams.
func DisableUDPChecksums(conn *net.UDPConn) error {
	return setUDPSocketOption(conn, unix.SOL_SOCKET, unix.SO_NO_CHECK, 1)
}

// UDPSegmentControl encodes the native uint16 UDP_SEGMENT send control.
func UDPSegmentControl(size uint16) []byte {
	control := make([]byte, unix.CmsgSpace(2))
	header := (*unix.Cmsghdr)(unsafe.Pointer(&control[0]))
	header.Level = unix.SOL_UDP
	header.Type = unix.UDP_SEGMENT
	header.SetLen(unix.CmsgLen(2))
	binary.NativeEndian.PutUint16(control[unix.CmsgLen(0):], size)
	return control
}

// UDPGROControlBuffer allocates enough receive control space for one UDP_GRO message.
func UDPGROControlBuffer() []byte {
	return make([]byte, unix.CmsgSpace(4))
}

// UDPGROSegmentSize decodes the native int in UDP_GRO control data.
// Zero with no error means the socket delivered an ordinary datagram.
func UDPGROSegmentSize(control []byte) (int, error) {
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

func setUDPSocketOption(conn *net.UDPConn, level, option, value int) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	var optionErr error
	err = raw.Control(func(fd uintptr) {
		optionErr = unix.SetsockoptInt(int(fd), level, option, value)
	})
	if err != nil {
		return err
	}
	return optionErr
}
