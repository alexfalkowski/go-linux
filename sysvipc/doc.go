//go:build linux

// Package sysvipc provides typed access to Linux System V message queues and
// semaphore sets. IDs and keys are scoped to the calling thread's IPC
// namespace. Objects persist until removed or their IPC namespace is destroyed.
package sysvipc
