//go:build linux

package route

import (
	"os"

	"github.com/alexfalkowski/go-linux/v7/internal/nsfd"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// LinkMove selects the optional rename applied with a namespace move.
type LinkMove struct {
	// Name is a literal destination name of at most 15 bytes. Empty keeps the
	// existing name and requires it to be available in the destination.
	Name string
}

// AddVethWithPeerIn creates Name in the connection's network namespace
// and PeerName in target in one exclusive create request. Both names must be
// literal interface names of 1 to 15 bytes, available in their respective
// namespaces. The operation requires network administration privileges in both.
//
// The caller retains ownership of target. A nil, uninitialized, or non-network
// target matches [os.ErrInvalid]. A closed target matches [os.ErrClosed]. The
// calling thread stays in its current namespace.
//
// Deleting either endpoint deletes the pair. Closing the connection releases
// the socket. After an ambiguous exchange error, inspect both namespaces to
// determine whether creation succeeded.
func (c *Conn) AddVethWithPeerIn(config VethConfig, target *namespace.Handle) error {
	if !config.validNames() || target == nil || c.conn == nil {
		return os.ErrInvalid
	}

	fd, err := c.duplicateNetworkNamespace(target)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	namespaceFD := scalar(unix.IFLA_NET_NS_FD, uint32(fd)) //nolint:gosec // A Linux descriptor is a nonnegative C int.
	return c.addVeth(config, namespaceFD)
}

// MoveLink moves a positive index from the connection's network namespace to
// target, a live network namespace handle borrowed for the request. It does not
// change the calling thread's namespace. Linux may bring the link down, remove
// namespace-local configuration, and assign another index. Observe both
// namespaces after a move or an error, since a rename can fail after the move.
// Passing the source namespace requests only the optional rename.
func (c *Conn) MoveLink(index int, target *namespace.Handle, move LinkMove) error {
	invalidName := move.Name != "" && !validLiteralName(move.Name)
	if !validIndex(index) || target == nil || invalidName || c.conn == nil {
		return os.ErrInvalid
	}

	fd, err := c.duplicateNetworkNamespace(target)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	attributes := []netlink.Attribute{
		scalar(unix.IFLA_NET_NS_FD, uint32(fd)), //nolint:gosec // A Linux descriptor is a nonnegative C int.
	}
	if move.Name != "" {
		attributes = append(attributes, netlink.Attribute{Type: unix.IFLA_IFNAME, Data: append([]byte(move.Name), 0)})
	}
	data, err := appendAttributes(indexedLinkHeader(index), attributes)
	if err != nil {
		return err
	}

	return c.execute(unix.RTM_SETLINK, 0, data)
}

func (c *Conn) duplicateNetworkNamespace(target *namespace.Handle) (int, error) {
	namespaceRef := (*nsfd.Handle)(target)
	raw, err := namespaceRef.File().SyscallConn()
	if err != nil {
		return -1, err
	}

	// Hold an independent namespace reference through the serialized exchange.
	// Control pins the original only while inspecting and duplicating it.
	var (
		duplicate int
		callErr   error
	)
	err = raw.Control(func(fd uintptr) {
		if namespaceRef.Kind() != unix.CLONE_NEWNET {
			callErr = os.ErrInvalid
			return
		}
		if c.conn.Closed() {
			callErr = os.ErrClosed
			return
		}

		newFD, err := unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
		if err != nil {
			callErr = os.NewSyscallError("fcntl", err)
			return
		}

		duplicate = newFD
	})
	if err != nil {
		return -1, os.ErrClosed
	}
	if callErr != nil {
		return -1, callErr
	}
	return duplicate, nil
}
