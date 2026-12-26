//go:build linux

package netlink_test

import (
	"encoding/binary"
	"fmt"
	"time"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"github.com/alexfalkowski/go-linux/v7/socket"
)

func ExampleConn_LookupFamily() {
	deadline := time.Now().Add(5 * time.Second)
	conn, err := netlink.OpenWithDeadline(socket.Generic, netlink.Options{}, deadline)
	if err != nil {
		panic(err)
	}
	defer conn.Close()

	family, err := conn.LookupFamily("nlctrl")
	if err != nil {
		panic(err)
	}
	fmt.Println(family.Name, family.ID)

	// Output: nlctrl 16
}

func ExampleConn_Dump() {
	deadline := time.Now().Add(5 * time.Second)
	conn, err := netlink.OpenWithDeadline(socket.Generic, netlink.Options{}, deadline)
	if err != nil {
		panic(err)
	}
	defer conn.Close()

	data, err := (netlink.GenericMessage{Command: netlink.GetFamilyCommand, Version: 2}).MarshalBinary()
	if err != nil {
		panic(err)
	}
	response, err := conn.Dump(netlink.Message{Header: netlink.Header{Type: netlink.ControllerID}, Data: data})
	if err != nil {
		panic(err) // response.Messages still holds any complete replies received.
	}
	fmt.Println(response.Complete, response.Done.Code)

	// Output: true errno 0
}

func ExampleUnmarshalAttributes() {
	data, err := netlink.MarshalAttributes([]netlink.Attribute{
		{Type: 1, Data: []byte("name\x00")},
		{Type: 2 | netlink.NetworkByteOrder, Data: binary.BigEndian.AppendUint32(nil, 42)},
	})
	if err != nil {
		panic(err)
	}

	attributes, err := netlink.UnmarshalAttributes(data)
	if err != nil {
		panic(err)
	}
	name, err := attributes[0].String()
	if err != nil {
		panic(err)
	}
	value, err := attributes[1].Uint32()
	if err != nil {
		panic(err)
	}
	fmt.Println(name, value)

	// Output: name 42
}
