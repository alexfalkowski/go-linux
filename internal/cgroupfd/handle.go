//go:build linux

// Package cgroupfd shares a captured cgroup directory with facilities that
// need to borrow its identity.
package cgroupfd

import "os"

// Handle retains the file without exposing it on the public group.
type Handle struct {
	file *os.File
}

// New holds the owned directory file.
func New(file *os.File) *Handle {
	return &Handle{file: file}
}

// File returns the directory for internal lifetime-protected operations.
func (h *Handle) File() *os.File {
	return h.file
}
