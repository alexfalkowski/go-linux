//go:build linux

package uevent_test

import (
	"fmt"

	"github.com/alexfalkowski/go-linux/v7/uevent"
)

func ExampleParseEvent() {
	captured := []byte("add@/devices/virtual/net/example0\x00" +
		"ACTION=add\x00DEVPATH=/devices/virtual/net/example0\x00" +
		"SUBSYSTEM=net\x00INTERFACE=example0\x00")
	event, err := uevent.ParseEvent(captured)
	if err != nil {
		panic(err)
	}
	fmt.Println(event.Action, event.Subsystem, event.Properties["INTERFACE"])

	// Output: add net example0
}
