//go:build linux

// Package uring provides owned Linux io_uring queues for asynchronous
// positional and vectored file I/O, file allocation and sync, fixed file and
// buffer tables, DMA-BUF transfers, independent batches, linked operations,
// timeouts, request cancellation, one-shot readiness polls, and eventfd
// completion notifications.
// Callers correlate completions with request IDs and leave each submitted
// buffer available exclusively to its request until the queue returns it.
package uring
