//go:build linux

package sockdiag_test

import (
	"fmt"
	"net"
	"time"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/netlink/sockdiag"
)

func ExampleConn_TCP() {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		panic(err)
	}
	defer listener.Close()

	conn, err := sockdiag.Open(netlink.Options{})
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	sockets, err := conn.TCP(sockdiag.IPv4, sockdiag.Listen)
	if err != nil {
		panic(err)
	}
	local := listener.Addr().(*net.TCPAddr).AddrPort()
	for _, entry := range sockets {
		if entry.Local == local && entry.State == sockdiag.Listen {
			fmt.Println("found the listening socket")
		}
	}

	// Output: found the listening socket
}
