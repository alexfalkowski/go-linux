//go:build linux

// Package pty opens matched Linux pseudoterminal pairs and sets their window
// size. Open returns two standard files for caller-managed I/O and cleanup.
// Use the slave for a child's standard streams and the master to exchange
// terminal data with the child. Child startup and waiting use [os/exec].
package pty
