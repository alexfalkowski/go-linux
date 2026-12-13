//go:build linux

package test

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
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

// DisableUDPChecksums enables SO_NO_CHECK on an IPv4 sender. Linux rejects
// UDP segmentation in this configuration but permits ordinary datagrams.
func DisableUDPChecksums(conn *net.UDPConn) error {
	return setUDPSocketOption(conn, unix.SOL_SOCKET, unix.SO_NO_CHECK, 1)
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
