//go:build linux

package socket_test

import (
	"bytes"
	"slices"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

const udpBatchSize = 16

func BenchmarkUDPConn(b *testing.B) {
	sender, receiver := test.LoopbackUDP(b)
	payload, datagrams := udpBenchmarkPayload()
	buffer := make([]byte, udpSegmentSize+1)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()

	for b.Loop() {
		for _, datagram := range datagrams {
			n, err := sender.Write(datagram)
			if err != nil {
				require.NoError(b, err)
			}
			if n != len(datagram) {
				require.Equal(b, len(datagram), n, "ordinary write payload bytes")
			}
		}
		for _, datagram := range datagrams {
			n, err := receiver.Read(buffer)
			if err != nil {
				require.NoError(b, err)
			}
			if !bytes.Equal(datagram, buffer[:n]) {
				require.Equal(b, datagram, buffer[:n], "delivered datagram boundary and contents")
			}
		}
	}
	reportUDPDatagrams(b)
}

func BenchmarkUDPOffload(b *testing.B) {
	sender, receiver := test.LoopbackUDP(b)
	require.NoError(b, test.EnableUDPGRO(receiver))
	payload, datagrams := udpBenchmarkPayload()
	buffer := make([]byte, len(payload))
	sendControl := test.UDPSegmentControl(udpSegmentSize)
	receiveControl := test.UDPGROControlBuffer()
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()

	for b.Loop() {
		_, _, err := sender.WriteMsgUDP(payload, sendControl, nil)
		if err != nil {
			require.NoError(b, err)
		}

		n, controlN, flags, _, err := receiver.ReadMsgUDPAddrPort(buffer, receiveControl)
		if err != nil {
			require.NoError(b, err)
		}
		if flags&(test.UDPPayloadTruncated|test.UDPControlTruncated) != 0 {
			require.FailNowf(b, "truncated coalesced receive", "flags %#x", flags)
		}
		size, err := test.UDPGROSegmentSize(receiveControl[:controlN])
		if err != nil {
			require.NoError(b, err)
		}
		if n != len(payload) || size != udpSegmentSize {
			require.FailNowf(b, "receive must coalesce the whole group", "payload %d/%d, segment size %d/%d", n, len(payload), size, udpSegmentSize)
		}
		index := 0
		for datagram := range slices.Chunk(buffer[:n], size) {
			if !bytes.Equal(datagrams[index], datagram) {
				require.Equal(b, datagrams[index], datagram, "delivered datagram %d boundary and contents", index)
			}
			index++
		}
	}
	reportUDPDatagrams(b)
}

func udpBenchmarkPayload() ([]byte, [][]byte) {
	payload := make([]byte, (udpBatchSize-1)*udpSegmentSize+udpFinalSize)
	datagrams := slices.Collect(slices.Chunk(payload, udpSegmentSize))
	const pattern = "abcdefghijklmnop"
	for index, datagram := range datagrams {
		for offset := range datagram {
			datagram[offset] = pattern[(index+offset)%len(pattern)]
		}
	}
	return payload, datagrams
}

func reportUDPDatagrams(b *testing.B) {
	b.Helper()
	b.ReportMetric(float64(b.N)*udpBatchSize/b.Elapsed().Seconds(), "datagrams/s")
}
