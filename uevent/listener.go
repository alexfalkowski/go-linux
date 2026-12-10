//go:build linux

package uevent

import (
	"errors"
	"os"
	"time"

	"github.com/alexfalkowski/go-linux/v7/socket"
	"golang.org/x/sys/unix"
)

const (
	kernelGroup   = 1
	datagramLimit = 64 << 10
)

var (
	// ErrTruncated means the receive bound discarded part of a datagram.
	ErrTruncated = errors.New("uevent: truncated datagram")
	// ErrUnexpectedSender means a datagram arrived outside the kernel multicast stream.
	ErrUnexpectedSender = errors.New("uevent: unexpected sender")
)

// Options selects the listener's receive bound. The zero value uses the default.
type Options struct {
	// DatagramSize is the maximum number of bytes read per datagram. Zero means
	// 64 KiB. Positive values up to 64 KiB are accepted.
	DatagramSize int
}

// Listen binds a listener to the kernel device-event group in the calling
// thread's network namespace. Invalid options match os.ErrInvalid. On failure
// no listener is returned and any acquired descriptor is closed.
func Listen(options Options) (*Listener, error) {
	size := options.DatagramSize
	if size < 0 || size > datagramLimit {
		return nil, os.ErrInvalid
	}
	if size == 0 {
		size = datagramLimit
	}

	address := socket.NetlinkAddress{Groups: kernelGroup}
	conn, err := socket.OpenNetlink(unix.NETLINK_KOBJECT_UEVENT, address)
	if err != nil {
		return nil, err
	}
	return &Listener{conn: conn, size: size}, nil
}

// Listener owns a device-event socket. Its methods are safe concurrently, and
// concurrent readers compete for events. The zero value returns os.ErrInvalid
// from every method. Do not copy a Listener after use.
type Listener struct {
	conn *socket.Conn
	size int
}

// ReadEvent consumes one datagram. It verifies the Netlink sender address for
// kernel multicast. Linux can also deliver privileged replays on that group.
// Errors return a zero Event and leave ownership with the caller. ENOBUFS
// reports queue overflow, and ErrTruncated reports a discarded tail. To rebuild
// an inventory after either error, open a fresh listener in the same network
// namespace before rescanning. Close the old listener and reconcile events from
// the new one against current device state. Repeat if the new listener loses data.
func (l *Listener) ReadEvent() (Event, error) {
	if l.conn == nil {
		return Event{}, os.ErrInvalid
	}

	buffer := make([]byte, l.size)
	message, err := l.conn.Receive(buffer, 0)
	if err != nil {
		return Event{}, err
	}

	address, ok := message.From.(socket.NetlinkAddress)
	if !ok || address.PortID != 0 || address.Groups != kernelGroup {
		return Event{}, ErrUnexpectedSender
	}
	if message.Flags&socket.Truncated != 0 {
		return Event{}, ErrTruncated
	}
	return ParseEvent(buffer[:message.N])
}

// SetReadDeadline bounds pending and future reads. Zero clears the deadline.
// Expiry matches os.ErrDeadlineExceeded and leaves the listener open.
func (l *Listener) SetReadDeadline(deadline time.Time) error {
	if l.conn == nil {
		return os.ErrInvalid
	}
	return l.conn.SetReadDeadline(deadline)
}

// Close releases the socket and interrupts pending reads. Repeated Close and
// operations after closure match os.ErrClosed.
func (l *Listener) Close() error {
	if l.conn == nil {
		return os.ErrInvalid
	}
	return l.conn.Close()
}
