//go:build linux

// Package uring provides owned Linux io_uring queues for asynchronous
// positional file I/O, including I/O through fixed file and buffer tables.
// Callers correlate completions with request IDs and leave each submitted
// buffer available exclusively to its request until the queue returns it.
package uring
