//go:build linux

package keyring

import (
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ReleaseAuthority clears the authority on the calling OS thread. It is safe
// to call when the thread has no authority. It leaves the construction pending
// and does not revoke the authorization key. A helper that still possesses
// the token can assume authority again.
func ReleaseAuthority() error {
	_, err := unix.KeyctlInt(unix.KEYCTL_ASSUME_AUTHORITY, 0, 0, 0, 0)
	return os.NewSyscallError("keyctl release authority", err)
}

// CompletionDestination selects an additional link to make when a helper
// completes a request. Use [CompleteWithoutLink], [CompleteToRequestor], or
// convert a positive [RingID] to select a specific writable ring.
type CompletionDestination int32

// CompleteWithoutLink completes the key and keeps any existing request links.
const CompleteWithoutLink CompletionDestination = 0

// CompleteToRequestor selects the destination recorded in the authorization key.
const CompleteToRequestor CompletionDestination = unix.KEY_SPEC_REQUESTOR_KEYRING

func (destination CompletionDestination) valid() bool {
	return destination >= CompleteWithoutLink || destination == CompleteToRequestor
}

// AssumeAuthority installs the authorization for this key on the calling OS
// thread, replacing any previous authority. The helper must possess the
// authorization key with Search permission. While the authority is valid,
// [Request] and [RequestWithCallout] also search the requestor's credential
// keyrings for ordinary keys when the helper has no match. Use [RingID.Search]
// on a trusted ring for credentials that must come from the helper itself.
// The returned ID can be read with [KeyID.Read] to obtain the request callout.
// It retains no reference. Keep assumption, callout handling, completion, and
// release on one locked OS thread. A completed key invalidates the token.
func (key KeyID) AssumeAuthority() (KeyID, error) {
	if key <= 0 {
		return 0, os.ErrInvalid
	}

	id, err := unix.KeyctlInt(unix.KEYCTL_ASSUME_AUTHORITY, int(key), 0, 0, 0)
	if err != nil {
		return 0, os.NewSyscallError("keyctl assume authority", err)
	}

	return KeyID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// Instantiate completes a pending key using the authority assumed on the
// calling OS thread. Linux copies and validates the payload according to the
// key type and applies any destination link checks. On success the
// authorization key becomes unusable.
func (key KeyID) Instantiate(payload []byte, destination CompletionDestination) error {
	if key <= 0 || !destination.valid() {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlBuffer(unix.KEYCTL_INSTANTIATE, int(key), payload, int(destination))
	return os.NewSyscallError("keyctl instantiate", err)
}

// Reject completes a pending key with a cached Linux errno using the authority
// assumed on the calling OS thread. Supply a positive errno and a timeout in
// whole seconds through the uint32 limit. Zero expires the key immediately.
// Linux computes expiry from wall-clock seconds. Linux can complete the
// negative key and invalidate the authorization even if allocating the
// destination link fails.
func (key KeyID) Reject(errno syscall.Errno, timeout time.Duration, destination CompletionDestination) error {
	const maxErrno = 4095
	invalidErrno := errno == 0 || errno >= maxErrno
	if key <= 0 || invalidErrno || !validKeyTimeout(timeout) || !destination.valid() {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_REJECT, int(key), int(timeout/time.Second), int(errno), int(destination))
	return os.NewSyscallError("keyctl reject", err)
}

// Negate is the ENOKEY form of [KeyID.Reject]. It completes the pending key
// with a negative result cached until its timeout expires. It has the same
// timeout, authority, and destination behavior as Reject.
func (key KeyID) Negate(timeout time.Duration, destination CompletionDestination) error {
	if key <= 0 || !validKeyTimeout(timeout) || !destination.valid() {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_NEGATE, int(key), int(timeout/time.Second), int(destination), 0)
	return os.NewSyscallError("keyctl negate", err)
}
