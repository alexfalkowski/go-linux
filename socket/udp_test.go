//go:build linux

package socket_test

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"slices"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/socket"
	"github.com/stretchr/testify/require"
)

const (
	udpSegmentSize = 1200
	udpFinalSize   = 173
)

func TestUDPSegmentationPreservesDatagramBoundariesWithoutGRO(t *testing.T) {
	loopback := netip.AddrFrom4([4]byte{127, 0, 0, 1})
	sender := test.ListenUDP(t, loopback)
	receiver := test.ListenUDP(t, loopback)
	from := sender.LocalAddr().(*net.UDPAddr).AddrPort()
	destination := receiver.LocalAddr().(*net.UDPAddr)
	want := udpOffloadDatagrams()
	payload := bytes.Join(want, nil)
	buffer := make([]byte, 3*udpSegmentSize)
	control := socket.NewUDPGROBuffer()

	n, err := socket.SendUDPSegments(sender, payload, udpSegmentSize, destination)
	require.NoError(t, err)
	require.Equal(t, len(payload), n)

	for _, datagram := range want {
		msg, err := socket.ReceiveUDP(receiver, buffer, control)
		require.NoError(t, err)
		require.Equal(t, from, msg.From)
		require.Zero(t, msg.Flags&(socket.Truncated|socket.ControlTruncated))
		require.Zero(t, msg.SegmentSize, "GRO is disabled on this receiver")
		require.Equal(t, datagram, buffer[:msg.N])
	}
}

func TestUDPGROReportsObservedCoalescingAndPreservesTheShortFinalDatagram(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, socket.EnableUDPGRO(receiver))
	want := udpOffloadDatagrams()
	buffer := make([]byte, 3*udpSegmentSize)
	control := socket.NewUDPGROBuffer()

	ordinary := []byte("ordinary datagram")
	_, err := sender.Write(ordinary)
	require.NoError(t, err)
	msg, err := socket.ReceiveUDP(receiver, buffer, control)
	require.NoError(t, err)
	require.Zero(t, msg.Flags&(socket.Truncated|socket.ControlTruncated), "ordinary datagram must fit")
	require.Zero(t, msg.SegmentSize, "enabling GRO alone does not coalesce a read")
	require.Equal(t, ordinary, buffer[:msg.N])

	payload := bytes.Join(want, nil)
	writeSegmentedUDP(t, sender, payload)

	msg, err = socket.ReceiveUDP(receiver, buffer, control)
	require.NoError(t, err)
	require.Zero(t, msg.Flags&(socket.Truncated|socket.ControlTruncated), "coalesced group must fit")
	require.Equal(t, len(payload), msg.N, "one read must contain the whole group")
	size := msg.SegmentSize
	require.Equal(t, udpSegmentSize, size, "the receive must include UDP_GRO metadata")
	require.Equal(t, want, slices.Collect(slices.Chunk(buffer[:msg.N], size)))
}

func TestUDPGROReportsPayloadTruncation(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, socket.EnableUDPGRO(receiver))
	payload := bytes.Join(udpOffloadDatagrams(), nil)
	buffer := make([]byte, len(payload)-1)
	control := socket.NewUDPGROBuffer()

	writeSegmentedUDP(t, sender, payload)

	msg, err := socket.ReceiveUDP(receiver, buffer, control)
	require.NoError(t, err)
	require.Equal(t, socket.Truncated, msg.Flags&(socket.Truncated|socket.ControlTruncated))
	require.Equal(t, payload[:len(buffer)], buffer[:msg.N])
	size := msg.SegmentSize
	require.Equal(t, udpSegmentSize, size, "control metadata survives payload truncation")
}

func TestUDPGROReportsControlTruncation(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, socket.EnableUDPGRO(receiver))
	payload := bytes.Join(udpOffloadDatagrams(), nil)
	buffer := make([]byte, len(payload))

	writeSegmentedUDP(t, sender, payload)

	msg, err := socket.ReceiveUDP(receiver, buffer, nil)
	require.NoError(t, err)
	require.Equal(t, socket.ControlTruncated, msg.Flags&(socket.Truncated|socket.ControlTruncated))
	require.Zero(t, msg.SegmentSize, "no segment size fits without a control buffer")
	require.Equal(t, payload, buffer[:msg.N])
}

func TestUDPGROReportsBothTruncationFlags(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, socket.EnableUDPGRO(receiver))
	payload := bytes.Join(udpOffloadDatagrams(), nil)
	buffer := make([]byte, udpSegmentSize)

	writeSegmentedUDP(t, sender, payload)

	msg, err := socket.ReceiveUDP(receiver, buffer, nil)
	require.NoError(t, err)
	const both = socket.Truncated | socket.ControlTruncated
	require.Equal(t, both, msg.Flags&both)
	require.Zero(t, msg.SegmentSize, "missing control data hides datagram boundaries")
	require.Equal(t, payload[:len(buffer)], buffer[:msg.N])
}

func TestUDPSegmentationRejectsDisabledChecksums(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, test.DisableUDPChecksums(sender))
	payload := bytes.Join(udpOffloadDatagrams(), nil)

	_, err := socket.SendUDPSegments(sender, payload, udpSegmentSize, nil)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	t.Logf("UDP_SEGMENT with SO_NO_CHECK: %v", err)

	ordinary := []byte("ordinary datagram")
	_, err = sender.Write(ordinary)
	require.NoError(t, err)
	buffer := make([]byte, len(payload))
	n, err := receiver.Read(buffer)
	require.NoError(t, err)
	require.Equal(t, ordinary, buffer[:n], "the same socket still sends ordinary datagrams")
}

func udpOffloadDatagrams() [][]byte {
	return [][]byte{
		bytes.Repeat([]byte{'a'}, udpSegmentSize),
		bytes.Repeat([]byte{'b'}, udpSegmentSize),
		bytes.Repeat([]byte{'c'}, udpFinalSize),
	}
}

func writeSegmentedUDP(t *testing.T, sender *net.UDPConn, payload []byte) {
	t.Helper()
	n, err := socket.SendUDPSegments(sender, payload, udpSegmentSize, nil)
	require.NoError(t, err)
	require.Equal(t, len(payload), n)
}

func TestUDPOffloadValidation(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	_, err := socket.SendUDPSegments(sender, []byte("x"), 0, nil)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.NoError(t, socket.EnableUDPGRO(receiver))
	require.NoError(t, socket.DisableUDPGRO(receiver))
	writeSegmentedUDP(t, sender, bytes.Repeat([]byte{1}, 2*udpSegmentSize))
	msg, err := socket.ReceiveUDP(receiver, make([]byte, 2*udpSegmentSize), socket.NewUDPGROBuffer())
	require.NoError(t, err)
	require.Equal(t, udpSegmentSize, msg.N)
	require.Zero(t, msg.SegmentSize)
}
