//go:build linux

// Package mqueue exchanges whole, prioritized messages between processes in a
// Linux IPC namespace using named POSIX message queues.
//
// A queue name and each open handle have separate lifetimes. Close releases
// an open handle. Unlink removes the name while existing handles can continue
// using the queue. Names, permissions, resource limits, and message ordering
// are enforced by Linux.
//
// A queue name has a leading slash and a single component. Empty components,
// additional slashes, dot components, and NUL bytes match os.ErrInvalid.
package mqueue
