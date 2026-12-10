//go:build linux

// Package sockdiag queries Linux TCP sockets through [sock_diag(7)]. A Conn
// observes sockets in its opening network namespace. Results describe a dump
// taken while socket state can change. The records hold no socket references.
//
// See the [usage guide] for state selection, queue units, and error handling.
//
// [sock_diag(7)]: https://man7.org/linux/man-pages/man7/sock_diag.7.html
// [usage guide]: https://github.com/alexfalkowski/go-linux/blob/master/docs/netlink-sockdiag.md
package sockdiag
