# 🔌 Device events

Use `github.com/alexfalkowski/go-linux/v7/uevent` to observe changes to devices
visible to a Linux network namespace. Subscribe before building an initial
inventory, then reconcile notifications with current device state. Use
[sysfs](sysfs.md) to inspect network and block devices.

## Read an event

```go
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/alexfalkowski/go-linux/v7/uevent"
)

func main() {
	listener, err := uevent.Listen(uevent.Options{})
	if err != nil {
		log.Print(err)
		return
	}
	defer listener.Close()

	if err := listener.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		log.Print(err)
		return
	}
	event, err := listener.ReadEvent()
	if err != nil {
		log.Print(err)
		return
	}
	fmt.Println(event.Action, event.Subsystem, event.DevPath)
}
```

`DevPath` is a kernel path rooted at the sysfs mount, such as
`/devices/virtual/net/example0`. `Properties` includes the fields reported
by Linux, including unknown keys and values. Actions added by newer kernels
remain available as strings. Each successful read owns its event data.

## Visibility and recovery

Linux routes namespace-tagged events to the network namespace that owns the
device. Untagged events are visible in network namespaces owned by the initial
user namespace. Open the listener in the namespace you intend to observe.
The listener checks the kernel multicast sender address. That stream includes
events replayed through the kernel by authorized processes, and device state
may change again before a lookup.
[Linux event routing](https://github.com/torvalds/linux/blob/v7.0/lib/kobject_uevent.c).

The default receive bound is 64 KiB per datagram. Use `Options.DatagramSize`
to choose a smaller bound. A read returns no event for a truncated datagram
(`uevent.ErrTruncated`) or kernel-reported queue overflow (`syscall.ENOBUFS`).
Use `errors.Is` to detect either error. After an overflow, the old socket can
still hold earlier events and can drop more while congested without reporting
another overflow. Linux allocates `SEQNUM` globally, so visible events can
have sequence gaps during normal operation.

To rebuild an inventory after loss, use the following sequence.

1. Open a fresh listener in the same network namespace before starting the
   scan. If a small receive bound caused truncation, increase it on the new
   listener.
2. Close the old listener and rescan the devices you track.
3. For each event on the new listener, look up the device's current state
   before updating the inventory. A queued event can precede the scan's
   observation of that device. If the new listener reports loss, repeat from
   step 1.

A read waits until an event arrives, the deadline expires, or another
goroutine closes the listener. A zero deadline clears an existing deadline.
Concurrent reads compete for events. Use one reader if your application
processes events in receive order.
