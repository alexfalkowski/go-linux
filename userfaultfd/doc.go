//go:build linux

// Package userfaultfd handles page faults on caller-owned Linux mappings.
// A handler subscribes to user-mode faults, reports the faulting registration
// and offset, and lets a resolver supply pages, map cached backing pages, or
// clear write protection before waking waiters. A handler can also report
// fork, remap, page discard, and unmap notifications in the same stream as
// faults. A fork notification transfers ownership of the child handler to
// the reader.
// Keep the resolver's memory independent of registered ranges. Resolve pages
// before letting Go code perform accesses that would fault. Unregister a minor-fault
// range before Go accesses it because reclaimed entries can fault again. A fault in Go can stall
// garbage collection and prevent a Go resolver in the same process from running.
// A native worker accessing the mapping inside a cgo call can fault on demand
// while the Go resolver serves events.
package userfaultfd
