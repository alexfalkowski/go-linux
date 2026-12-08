//go:build linux

// Package nsfd shares namespace ownership internals with facilities that
// borrow namespace references for their own operations.
package nsfd

import "os"

// New stores the adopted file and its verified namespace type.
func New(file *os.File, kind int) *Handle {
	return &Handle{file: file, kind: kind}
}

// Handle holds the file and verified type behind a namespace owner. The public
// owner defines its own methods and keeps the file inaccessible outside this module.
type Handle struct {
	file *os.File
	kind int
}

// File returns the owner file for internal lifetime-protected operations.
func (h *Handle) File() *os.File {
	return h.file
}

// Kind returns the namespace type recorded at adoption.
func (h *Handle) Kind() int {
	return h.kind
}
