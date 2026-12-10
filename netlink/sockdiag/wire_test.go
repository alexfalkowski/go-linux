//go:build linux

package sockdiag //nolint:testpackage // Malformed kernel replies require wire fixtures while the decoder stays private.

import (
	"net/netip"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/stretchr/testify/require"
)

// The typed connection reads kernel replies directly. Wire fixtures exercise
// reply conditions Linux does not reliably emit through that public API.
func TestTCPReplyPreservesMappedAddressAndUnknownState(t *testing.T) {
	reply := test.TCPDiagnosticReply()

	sockets, err := decodeTCPRecords(IPv6, []netlink.Message{reply})
	require.NoError(t, err)
	require.Equal(t, []TCPSocket{{
		Local:        netip.MustParseAddrPort("[::ffff:192.0.2.1]:443"),
		Remote:       netip.MustParseAddrPort("[2001:db8::2]:50000"),
		ReceiveQueue: 0x01020304,
		SendQueue:    0x05060708,
		State:        42,
	}}, sockets)
}

func TestTCPReplyDiscardsRecordsAfterMalformedPayload(t *testing.T) {
	reply := test.TCPDiagnosticReply()
	truncated := reply
	truncated.Data = truncated.Data[:40]

	sockets, err := decodeTCPRecords(IPv6, []netlink.Message{reply, truncated})
	require.ErrorIs(t, err, netlink.ErrMalformed)
	require.Nil(t, sockets, "a malformed record invalidates the whole dump")

	badAttributes := reply
	badAttributes.Data = append(badAttributes.Data, 0xff)
	sockets, err = decodeTCPRecords(IPv6, []netlink.Message{badAttributes})
	require.ErrorIs(t, err, netlink.ErrMalformed)
	require.Nil(t, sockets)
}

func TestTCPReplyRejectsUnexpectedFamilyOrType(t *testing.T) {
	reply := test.TCPDiagnosticReply()

	sockets, err := decodeTCPRecords(IPv4, []netlink.Message{reply})
	require.ErrorIs(t, err, netlink.ErrUnexpectedReply)
	require.Nil(t, sockets, "a reply in another family cannot describe the requested sockets")

	reply.Header.Type = netlink.Noop
	sockets, err = decodeTCPRecords(IPv6, []netlink.Message{reply})
	require.ErrorIs(t, err, netlink.ErrUnexpectedReply)
	require.Nil(t, sockets, "a reply for another operation cannot be decoded as TCP")
}
