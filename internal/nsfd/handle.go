//go:build linux

// Package nsfd shares namespace ownership internals with facilities that
// borrow namespace references for their own operations.
package nsfd

import "os"

// Handle holds the file behind a namespace owner. The public owner defines
// its own methods and keeps the file inaccessible outside this module.
type Handle struct {
	file *os.File
}

// New stores a namespace file in the shared representation.
func New(file *os.File) *Handle {
	return &Handle{file: file}
}

// File returns the owner file for internal lifetime-protected operations.
func (h *Handle) File() *os.File {
	return h.file
}
