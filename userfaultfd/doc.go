//go:build linux

// Package userfaultfd handles missing-page faults on caller-owned Linux mappings.
// A handler subscribes to user-mode faults, reports the faulting registration
// and offset, and allows a resolver to supply or zero pages before waking waiters.
// Keep the resolver's memory independent of registered ranges. Populate pages
// before accessing them from Go. An unresolved fault in Go code can stall
// garbage collection and prevent a Go resolver in the same process from running.
// A native worker accessing the mapping inside a cgo call can fault on demand
// while the Go resolver serves events.
package userfaultfd
