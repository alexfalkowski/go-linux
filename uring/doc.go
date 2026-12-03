//go:build linux

// Package uring provides owned Linux io_uring queues for asynchronous
// positional file I/O, fixed file and buffer tables, and request cancellation.
// Callers correlate completions with request IDs and leave each submitted
// buffer available exclusively to its request until the queue returns it.
package uring
