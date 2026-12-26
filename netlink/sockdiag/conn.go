//go:build linux

package sockdiag

import (
	"os"
	"time"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// Open binds a socket diagnostics connection in the calling thread's current
// network namespace. Options and failure cleanup follow [netlink.Open]. The
// caller owns the returned connection and closes it after use.
func Open(options netlink.Options) (*Conn, error) {
	conn, err := netlink.Open(unix.NETLINK_SOCK_DIAG, options)
	if err != nil {
		return nil, err
	}

	return &Conn{conn: conn}, nil
}

// OpenWithDeadline opens a socket diagnostics connection with an initial
// request I/O deadline. Zero leaves I/O unbounded. The caller closes the
// connection. Setup and failure cleanup follow [netlink.OpenWithDeadline].
func OpenWithDeadline(options netlink.Options, deadline time.Time) (*Conn, error) {
	conn, err := netlink.OpenWithDeadline(unix.NETLINK_SOCK_DIAG, options, deadline)
	if err != nil {
		return nil, err
	}

	return &Conn{conn: conn}, nil
}

// Conn owns a socket diagnostics connection. Its methods are safe for
// concurrent use. Exchanges serialize, and deadlines bound exchange I/O.
// Zero-value operations return os.ErrInvalid. Valid calls after Close match
// os.ErrClosed. Do not copy a Conn after use.
type Conn struct {
	conn *netlink.Conn
}

// Close releases the diagnostics connection and interrupts pending I/O. It
// leaves the observed sockets alone. Repeated Close matches os.ErrClosed.
func (c *Conn) Close() error {
	if c.conn == nil {
		return os.ErrInvalid
	}

	return c.conn.Close()
}

// SetDeadline bounds pending and future exchange I/O. Pass a zero time to
// clear it. Expiry matches os.ErrDeadlineExceeded. An incomplete exchange
// closes the connection, as described by [netlink.Conn.Dump].
func (c *Conn) SetDeadline(deadline time.Time) error {
	if c.conn == nil {
		return os.ErrInvalid
	}

	return c.conn.SetDeadline(deadline)
}
