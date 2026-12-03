//go:build linux

// Package uring provides owned Linux io_uring queues for asynchronous
// positional file I/O. Callers correlate completions with request IDs and
// retain exclusive access to submitted buffers until the queue returns them.
package uring
