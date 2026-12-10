//go:build linux

package uevent_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/uevent"
	"github.com/stretchr/testify/require"
)

func TestParseEventPreservesUnknownValues(t *testing.T) {
	data := test.UeventDatagram("future@/devices/virtual/net/example@1",
		"ACTION=future", "DEVPATH=/devices/virtual/net/example@1", "SUBSYSTEM=net",
		"EMPTY=", "NEW=value=with=equals", "REPEATED=old", "REPEATED=new", "BINARY=\xff", "SEQNUM=42")
	event, err := uevent.ParseEvent(data)
	require.NoError(t, err)
	clear(data)

	require.Equal(t, uevent.Action("future"), event.Action)
	require.Equal(t, "/devices/virtual/net/example@1", event.DevPath)
	require.Equal(t, "net", event.Subsystem)
	require.Equal(t, map[string]string{
		"ACTION": "future", "DEVPATH": "/devices/virtual/net/example@1", "SUBSYSTEM": "net",
		"EMPTY": "", "NEW": "value=with=equals", "REPEATED": "new", "BINARY": "\xff", "SEQNUM": "42",
	}, event.Properties)
}

func TestParseEventRejectsMalformedRecords(t *testing.T) {
	valid := test.UeventDatagram("add@/devices/example", "ACTION=add", "DEVPATH=/devices/example", "SUBSYSTEM=net")
	for _, scenario := range []struct {
		name string
		data []byte
	}{
		{name: "empty"},
		{name: "missing record terminator", data: valid[:len(valid)-1]},
		{name: "empty action", data: test.UeventDatagram("@/devices/example", "ACTION=", "DEVPATH=/devices/example", "SUBSYSTEM=net")},
		{name: "relative path", data: test.UeventDatagram("add@devices/example", "ACTION=add", "DEVPATH=devices/example", "SUBSYSTEM=net")},
		{name: "missing action", data: test.UeventDatagram("add@/devices/example", "DEVPATH=/devices/example", "SUBSYSTEM=net")},
		{name: "conflicting action", data: test.UeventDatagram("add@/devices/example", "ACTION=remove", "DEVPATH=/devices/example", "SUBSYSTEM=net")},
		{name: "missing path", data: test.UeventDatagram("add@/devices/example", "ACTION=add", "SUBSYSTEM=net")},
		{name: "conflicting path", data: test.UeventDatagram("add@/devices/example", "ACTION=add", "DEVPATH=/devices/other", "SUBSYSTEM=net")},
		{name: "missing subsystem", data: test.UeventDatagram("add@/devices/example", "ACTION=add", "DEVPATH=/devices/example")},
		{name: "empty subsystem", data: test.UeventDatagram("add@/devices/example", "ACTION=add", "DEVPATH=/devices/example", "SUBSYSTEM=")},
		{name: "empty property", data: append(append([]byte(nil), valid...), 0)},
		{name: "missing property value separator", data: test.UeventDatagram("add@/devices/example", "ACTION=add", "DEVPATH=/devices/example", "SUBSYSTEM=net", "BROKEN")},
		{name: "empty property key", data: test.UeventDatagram("add@/devices/example", "ACTION=add", "DEVPATH=/devices/example", "SUBSYSTEM=net", "=broken")},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			event, err := uevent.ParseEvent(scenario.data)
			require.ErrorIs(t, err, uevent.ErrMalformed)
			require.Equal(t, uevent.Event{}, event)
		})
	}
}
