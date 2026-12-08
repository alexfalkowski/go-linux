//go:build linux

package keyring

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Request finds an existing key by type and description using the calling OS
// thread's credential keyrings. Linux searches the thread, process, and session
// rings and their searchable descendants. Use a locked OS thread when the
// search depends on a specific session or thread ring.
//
// A zero destination requests lookup alone. A positive destination links the
// key into that ring, subject to Write and Link permissions and any ring
// restriction. Linux can add or replace a matching link before a wait or
// final key validation fails. On such an error Linux does not undo the link.
// To link only after a successful lookup, pass zero and then call
// [RingID.Link] with the returned ID.
//
// Request never starts a request-key helper. Linux may wait interruptibly for
// a matching key already under construction or report a cached negative error.
// An absent key normally yields ENOKEY. The returned ID retains no reference.
func Request(kind Type, description string, destination RingID) (KeyID, error) {
	if kind == "" || destination < 0 {
		return 0, os.ErrInvalid
	}
	typeName, err := unix.BytePtrFromString(string(kind))
	if err != nil {
		return 0, os.ErrInvalid
	}
	name, err := unix.BytePtrFromString(description)
	if err != nil {
		return 0, os.ErrInvalid
	}
	// x/sys's RequestKey always passes a nonnull callout pointer, including
	// for an empty string. A null pointer keeps construction disabled.
	id, _, errno := unix.Syscall6(unix.SYS_REQUEST_KEY, uintptr(unsafe.Pointer(typeName)), uintptr(unsafe.Pointer(name)), 0, uintptr(destination), 0, 0)
	if errno != 0 {
		return 0, os.NewSyscallError("request_key", errno)
	}
	return KeyID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}
