//go:build linux

package route_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/netlink"
	"github.com/alexfalkowski/go-linux/v2/netlink/route"
)

func ExampleConn_Links() {
	conn, err := route.Open(netlink.Options{Validation: netlink.StrictValidation})
	if err != nil {
		panic(err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}
	links, err := conn.Links()
	if err != nil {
		panic(err)
	}
	for _, link := range links {
		if link.Flags&route.Loopback != 0 {
			fmt.Println(link.Name)
		}
	}

	// Output: lo
}

func ExampleConn_Routes() {
	conn, err := route.Open(netlink.Options{})
	if err != nil {
		panic(err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}
	routes, err := conn.Routes(route.IPv4)
	if err != nil {
		panic(err)
	}
	for _, entry := range routes {
		if !entry.Destination.Addr().Is4() {
			panic("unexpected address family")
		}
	}
	fmt.Println("IPv4 route dump complete")

	// Output: IPv4 route dump complete
}

func ExampleConn_AddVeth() { //nolint:testableexamples // TestAddVethExample runs this example in a private network namespace.
	// Run in a private network namespace with CAP_NET_ADMIN.
	conn, err := route.Open(netlink.Options{})
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	if err := conn.AddVeth(route.VethConfig{Name: "host0", PeerName: "peer0"}); err != nil {
		panic(err)
	}
	links, err := conn.Links()
	if err != nil {
		panic(err)
	}
	for _, link := range links {
		if link.Name == "host0" {
			if err := conn.DeleteLink(link.Index); err != nil {
				panic(err)
			}
			return // Deleting one endpoint removes both.
		}
	}
	panic("host0 is missing")
}

func TestAddVethExample(t *testing.T) {
	if !test.NetworkNamespace(t) {
		return
	}
	ExampleConn_AddVeth()
}
