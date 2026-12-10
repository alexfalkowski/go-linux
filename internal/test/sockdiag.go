//go:build linux

package test

import (
	"encoding/binary"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// TCPDiagnosticReply supplies an inet_diag_msg with an IPv4-mapped endpoint,
// an unknown TCP state, distinct queue counts, and an unknown attribute.
func TCPDiagnosticReply() netlink.Message {
	// Family, state, timer, retransmits, ports, source and destination addresses.
	data := []byte{
		unix.AF_INET6, 42, 0, 0,
		0x01, 0xbb, 0xc3, 0x50,
		0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff, 192, 0, 2, 1,
		0x20, 0x01, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2,
	}
	// Interface index, cookie words, expiry, queues, UID, and inode.
	for _, value := range []uint32{0, 0, 0, 0, 0x01020304, 0x05060708, 0, 0} {
		data = binary.NativeEndian.AppendUint32(data, value)
	}
	// One attribute header with no payload.
	data = binary.NativeEndian.AppendUint16(data, 4)
	data = binary.NativeEndian.AppendUint16(data, 994)
	return netlink.Message{Header: netlink.Header{Type: unix.SOCK_DIAG_BY_FAMILY}, Data: data}
}
