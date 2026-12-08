//go:build linux

package sysvipc

import (
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

// AttachmentMode selects one set of mapping permissions.
type AttachmentMode uint8

// ReadWrite allows reading and writing shared bytes. It is the zero mode.
const ReadWrite AttachmentMode = 0

// ReadOnly allows reading. Writing through the view can cause an address fault.
const ReadOnly AttachmentMode = 1

// Attachment owns one mapping in the current process. Do not copy it after
// first use. A zero Attachment owns nothing. Methods serialize with each
// other, and callers coordinate all view use with Close and all conflicting
// memory accesses, including between processes.
type Attachment struct {
	data   []byte
	mu     sync.Mutex
	closed bool
}

// Bytes returns a borrowed view with length and capacity equal to the
// segment's exact byte size. A zero or closed attachment returns nil. The
// view carries no Go-level protection for read-only mappings.
//
// Store bytes or offsets in the segment. Go pointers are forbidden in shared
// payloads. Stop using all views, subslices, or pointers before Close. Keeping
// a view or the Attachment reachable cannot keep the mapping alive after Close.
func (a *Attachment) Bytes() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.data
}

// Close detaches this mapping and invalidates all its views on success. It
// does not remove the segment or detach other mappings. On failure, the
// attachment remains owned and Close can be retried. Close returns
// os.ErrInvalid for a zero attachment and os.ErrClosed after successful Close.
// Detachment is explicit and does not depend on garbage collection.
func (a *Attachment) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.closed {
		return os.ErrClosed
	}
	if a.data == nil {
		return os.ErrInvalid
	}

	err := unix.SysvShmDetach(a.data)
	if err != nil {
		return err
	}

	a.data = nil
	a.closed = true
	return nil
}
