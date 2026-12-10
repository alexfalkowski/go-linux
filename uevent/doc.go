//go:build linux

// Package uevent listens for Linux kernel device-event multicast. A Listener
// receives events visible in the network namespace where it was opened. Use
// sysfs to inspect current properties and reconcile inventory after event loss.
//
// See the [usage guide] for event visibility and recovery.
//
// [usage guide]: https://github.com/alexfalkowski/go-linux/blob/master/docs/uevent.md
package uevent
