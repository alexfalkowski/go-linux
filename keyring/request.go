//go:build linux

package keyring

import (
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Request finds an existing key by type and description using the calling OS
// thread's credential keyrings. Linux searches the thread, process, and session
// rings and their searchable descendants. A helper that has assumed authority
// can also find ordinary keys in the requestor's rings. See [KeyID.AssumeAuthority].
// Use a locked OS thread when the search depends on a specific session or thread ring.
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

// RequestWithCallout searches like [Request] and lets Linux construct a key
// on a miss. Even an empty callout enables construction. Linux passes the
// callout through an authorization key to its configured request-key helper,
// normally /sbin/request-key. The string must contain no NUL bytes.
//
// A positive destination links a matching or newly constructed key to that
// ring. Zero leaves existing matches where they are and uses the calling
// thread's [DefaultRequestDestination] for construction. A failed request
// can leave a destination link, including a negative key cached until expiry.
// Use a separate writable ring for construction when other rings must stay
// outside the request cache. See [RingID.RestrictLinks].
//
// A request that starts a helper waits for the helper to exit.
// Waiting on an existing under-construction key is interruptible. This API
// supplies no Go cancellation and does not retry a failed request. Keep
// requests that depend on thread credentials on a locked OS thread.
func RequestWithCallout(kind Type, description, callout string, destination RingID) (KeyID, error) {
	validCallout := !strings.ContainsRune(callout, '\x00')
	if destination < 0 || !validKeyName(kind, description) || !validCallout {
		return 0, os.ErrInvalid
	}

	id, err := unix.RequestKey(string(kind), description, callout, int(destination))
	if err != nil {
		return 0, os.NewSyscallError("request_key", err)
	}

	return KeyID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// DefaultRequestDestination reads the calling OS thread's destination policy.
func DefaultRequestDestination() (RequestDestination, error) {
	return requestDestination(unix.KEY_REQKEY_DEFL_NO_CHANGE)
}

// SetDefaultRequestDestination sets and returns the previous destination
// policy of the calling OS thread. It also applies to implicit kernel requests
// on that thread. Setting [RequestThread] or [RequestProcess] can create the
// corresponding ring. Use a locked OS thread for changes and later requests.
func SetDefaultRequestDestination(destination RequestDestination) (RequestDestination, error) {
	switch destination {
	case RequestDefault, RequestThread, RequestProcess, RequestSession, RequestUser, RequestUserSession, RequestOriginalDestination:
		return requestDestination(int(destination))
	default:
		return RequestDefault, os.ErrInvalid
	}
}

// RequestDestination controls where Linux caches a newly constructed key
// when a request does not name a destination ring.
type RequestDestination uint8

// RequestDefault follows Linux's requestor, thread, process, session, and
// user-session fallback order.
const RequestDefault RequestDestination = unix.KEY_REQKEY_DEFL_DEFAULT

// RequestThread prefers the thread keyring. If absent, Linux tries the
// process, session, and user-session rings in order. Exec preserves this
// policy but clears the thread and process rings.
const RequestThread RequestDestination = unix.KEY_REQKEY_DEFL_THREAD_KEYRING

// RequestProcess prefers the process keyring. If absent, including after exec,
// Linux tries the session ring and then the user-session ring.
const RequestProcess RequestDestination = unix.KEY_REQKEY_DEFL_PROCESS_KEYRING

// RequestSession selects the session keyring, with a user-session fallback
// when no session keyring is installed.
const RequestSession RequestDestination = unix.KEY_REQKEY_DEFL_SESSION_KEYRING

// RequestUser selects the shared per-user keyring.
const RequestUser RequestDestination = unix.KEY_REQKEY_DEFL_USER_KEYRING

// RequestUserSession selects the shared per-user session keyring.
const RequestUserSession RequestDestination = unix.KEY_REQKEY_DEFL_USER_SESSION_KEYRING

// RequestOriginalDestination selects the original requestor's destination when the
// caller has assumed valid authority. Otherwise Linux follows the ordinary
// thread, process, session, and user-session fallback order.
const RequestOriginalDestination RequestDestination = unix.KEY_REQKEY_DEFL_REQUESTOR_KEYRING

func requestDestination(mode int) (RequestDestination, error) {
	previous, err := unix.KeyctlInt(unix.KEYCTL_SET_REQKEY_KEYRING, mode, 0, 0, 0)
	if err != nil {
		return RequestDefault, os.NewSyscallError("keyctl set request destination", err)
	}

	return RequestDestination(previous), nil //nolint:gosec // The kernel returns a small KEY_REQKEY_DEFL value.
}
