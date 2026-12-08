//go:build linux

// Package sysvipc provides typed access to Linux System V IPC message queues.
// Queue IDs and keys are scoped to the calling thread's IPC namespace. A queue
// persists until explicitly removed or its IPC namespace is destroyed.
package sysvipc
