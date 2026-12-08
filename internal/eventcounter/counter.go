//go:build linux

// Package eventcounter shares the private eventfd representation with kernel
// facilities that register an eventfd as a notification target.
package eventcounter

import "os"

// New takes ownership of file.
func New(file *os.File) *Counter {
	return &Counter{file: file}
}

// Counter holds the file owned by the public eventfd counter.
type Counter struct {
	file *os.File
}

// File borrows the file for an operation that protects its lifetime.
func (c *Counter) File() *os.File {
	return c.file
}
