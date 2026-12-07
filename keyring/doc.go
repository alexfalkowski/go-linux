//go:build linux

// Package keyring manages Linux keys and the keyrings that link to them.
//
// Key IDs are copyable kernel identities. Holding one does not retain a
// kernel reference or grant possession. Linux checks the calling OS thread's
// credentials and keyring links on each operation. Pin the goroutine with
// runtime.LockOSThread when several operations depend on the same thread's
// credentials, and keep session changes inside a dedicated worker process.
package keyring
