//go:build linux

package socket_test

import (
	"bytes"
	"net"
	"slices"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

const (
	udpSegmentSize = 1200
	udpFinalSize   = 173
)

func TestUDPSegmentationPreservesDatagramBoundariesWithoutGRO(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	want := udpOffloadDatagrams()
	buffer := make([]byte, 3*udpSegmentSize)
	control := test.UDPGROControlBuffer()

	writeSegmentedUDP(t, sender, bytes.Join(want, nil))

	for _, datagram := range want {
		n, controlN, flags, _, err := receiver.ReadMsgUDPAddrPort(buffer, control)
		require.NoError(t, err)
		require.Zero(t, flags, "each datagram must fit the receive buffers")
		require.Zero(t, controlN, "GRO is disabled on this receiver")
		require.Equal(t, datagram, buffer[:n])
	}
}

func TestUDPGROReportsObservedCoalescingAndPreservesTheShortFinalDatagram(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, test.EnableUDPGRO(receiver))
	want := udpOffloadDatagrams()
	buffer := make([]byte, 3*udpSegmentSize)
	control := test.UDPGROControlBuffer()

	ordinary := []byte("ordinary datagram")
	_, err := sender.Write(ordinary)
	require.NoError(t, err)
	n, controlN, flags, _, err := receiver.ReadMsgUDPAddrPort(buffer, control)
	require.NoError(t, err)
	require.Zero(t, flags, "ordinary receive must be complete")
	require.Zero(t, controlN, "enabling GRO alone does not coalesce a read")
	require.Equal(t, ordinary, buffer[:n])

	payload := bytes.Join(want, nil)
	writeSegmentedUDP(t, sender, payload)

	n, controlN, flags, _, err = receiver.ReadMsgUDPAddrPort(buffer, control)
	require.NoError(t, err)
	require.Zero(t, flags, "coalesced receive must be complete")
	require.Equal(t, len(payload), n, "one read must contain the whole group")
	size, err := test.UDPGROSegmentSize(control[:controlN])
	require.NoError(t, err)
	require.Equal(t, udpSegmentSize, size, "the receive must include UDP_GRO metadata")
	require.Equal(t, want, slices.Collect(slices.Chunk(buffer[:n], size)))
}

func TestUDPGROReportsPayloadTruncation(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, test.EnableUDPGRO(receiver))
	payload := bytes.Join(udpOffloadDatagrams(), nil)
	buffer := make([]byte, len(payload)-1)
	control := test.UDPGROControlBuffer()

	writeSegmentedUDP(t, sender, payload)

	n, controlN, flags, _, err := receiver.ReadMsgUDPAddrPort(buffer, control)
	require.NoError(t, err)
	require.Equal(t, test.UDPPayloadTruncated, flags&(test.UDPPayloadTruncated|test.UDPControlTruncated))
	require.Equal(t, payload[:len(buffer)], buffer[:n])
	size, err := test.UDPGROSegmentSize(control[:controlN])
	require.NoError(t, err)
	require.Equal(t, udpSegmentSize, size, "control metadata survives payload truncation")
}

func TestUDPGROReportsControlTruncation(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, test.EnableUDPGRO(receiver))
	payload := bytes.Join(udpOffloadDatagrams(), nil)
	buffer := make([]byte, len(payload))

	writeSegmentedUDP(t, sender, payload)

	n, controlN, flags, _, err := receiver.ReadMsgUDPAddrPort(buffer, nil)
	require.NoError(t, err)
	require.Equal(t, test.UDPControlTruncated, flags&(test.UDPPayloadTruncated|test.UDPControlTruncated))
	require.Zero(t, controlN, "no segment size fits without a control buffer")
	require.Equal(t, payload, buffer[:n])
}

func TestUDPSegmentationRejectsDisabledChecksums(t *testing.T) {
	sender, receiver := test.LoopbackUDP(t)
	require.NoError(t, test.DisableUDPChecksums(sender))
	payload := bytes.Join(udpOffloadDatagrams(), nil)

	_, _, err := sender.WriteMsgUDP(payload, test.UDPSegmentControl(udpSegmentSize), nil)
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
	control := test.UDPSegmentControl(udpSegmentSize)
	n, controlN, err := sender.WriteMsgUDP(payload, control, nil)
	require.NoError(t, err)
	require.Equal(t, len(payload), n, "segmented write payload bytes")
	require.Equal(t, len(control), controlN, "segmented write control bytes")
}
