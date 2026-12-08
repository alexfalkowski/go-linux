//go:build linux

// Package sysvipc provides typed access to Linux System V message queues,
// semaphore sets, and shared memory segments. IDs and keys are scoped to the
// calling thread's IPC namespace. Callers remove persistent objects explicitly
// and detach each shared memory mapping independently.
package sysvipc
