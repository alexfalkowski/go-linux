//go:build linux

package keyring

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// MoveMode controls how [RingID.Move] handles a matching destination link.
type MoveMode uint32

// MoveReplace allows a move to displace a key with the same type, domain tag, and description.
const MoveReplace MoveMode = 0

// MoveExclusive fails with EEXIST when a matching link exists in the destination.
const MoveExclusive MoveMode = unix.KEYCTL_MOVE_EXCL

// Scope selects a keyring relative to the calling OS thread's credentials.
type Scope int32

// Thread selects the calling OS thread's keyring.
const Thread Scope = unix.KEY_SPEC_THREAD_KEYRING

// Process selects the calling OS thread's process keyring.
const Process Scope = unix.KEY_SPEC_PROCESS_KEYRING

// Session selects the calling OS thread's session keyring.
const Session Scope = unix.KEY_SPEC_SESSION_KEYRING

// Current resolves a scoped ring with the kernel's search permission check.
// An absent Thread or Process ring yields ENOKEY. On Linux 7.4 resolving an
// absent Session returns the shared user-session ring without installing it.
func (scope Scope) Current() (RingID, error) {
	return scope.resolve(false)
}

// Ensure resolves a scoped ring, creating one when necessary. For Session,
// Linux installs a private ring if the current ring is absent or is the shared
// user-session ring. Use [NewSession] to always create a fresh session ring.
func (scope Scope) Ensure() (RingID, error) {
	return scope.resolve(true)
}

func (scope Scope) resolve(create bool) (RingID, error) {
	switch scope {
	case Thread, Process, Session:
		return resolveRing(int(scope), create)
	default:
		return 0, os.ErrInvalid
	}
}

// KernelRing selects an existing kernel-managed keyring by its Linux 7.4
// special key ID. Zero is invalid. These rings have no creation operation.
type KernelRing int32

// BPF selects the .bpf keyring for BPF program signatures.
const BPF KernelRing = -9

// DMVerity selects the .dm-verity keyring for device-mapper verity signatures.
const DMVerity KernelRing = -10

// FSVerity selects the .fs-verity keyring for filesystem verity signatures.
const FSVerity KernelRing = -11

// Resolve returns the serial of a kernel keyring using KEYCTL_GET_KEYRING_ID.
// Linux checks search permission. An unavailable ring yields ENOKEY on Linux
// 7.4. The returned ID grants no possession and does not keep the ring alive.
// Unknown selectors match os.ErrInvalid. Errors return a zero ID.
func (ring KernelRing) Resolve() (RingID, error) {
	switch ring {
	case BPF, DMVerity, FSVerity:
		return resolveRing(int(ring), false)
	default:
		return 0, os.ErrInvalid
	}
}

func resolveRing(selector int, create bool) (RingID, error) {
	id, err := unix.KeyctlGetKeyringID(selector, create)
	if err != nil {
		return 0, os.NewSyscallError("keyctl get keyring ID", err)
	}
	return RingID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// NewSession creates an anonymous session keyring and installs it on the
// calling OS thread, replacing that thread's previous session reference.
// Run it on a locked OS thread of a dedicated worker. Children started from
// that thread inherit the new ring. The thread should exit with the worker
// or remain locked until its goroutine exits.
func NewSession() (RingID, error) {
	id, err := unix.KeyctlInt(unix.KEYCTL_JOIN_SESSION_KEYRING, 0, 0, 0, 0)
	if err != nil {
		return 0, os.NewSyscallError("keyctl join session keyring", err)
	}

	return RingID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// RingID identifies a Linux keyring. Zero is invalid. Converting a RingID to
// [KeyID] gives access to the same object's metadata and lifecycle operations.
type RingID int32

// New creates a named keyring linked into ring. Linux can replace an existing
// link with the same type and description. The description must be nonempty
// and contain no NUL bytes.
func (ring RingID) New(description string) (RingID, error) {
	key, err := ring.add(Ring, description, nil)
	return RingID(key), err
}

// Add creates and links a key, or updates a matching key if Linux supports
// updates for its type. A new key can replace a matching link. An empty
// description asks the key type to derive one from the payload. Use New to
// create a ring. The kernel validates the type and payload.
func (ring RingID) Add(kind Type, description string, payload []byte) (KeyID, error) {
	if kind == Ring {
		return 0, os.ErrInvalid
	}

	return ring.add(kind, description, payload)
}

// Search looks for a key or ring of the given type and description in ring
// and searchable nested rings. Linux checks Search permission on the path and
// the match. It can report EACCES for a denied match, ENOKEY when absent, or
// a key state error. Search creates no link or key.
func (ring RingID) Search(kind Type, description string) (KeyID, error) {
	if ring <= 0 || !validKeyName(kind, description) {
		return 0, os.ErrInvalid
	}

	id, err := unix.KeyctlSearch(int(ring), string(kind), description, 0)
	if err != nil {
		return 0, os.NewSyscallError("keyctl search", err)
	}

	return KeyID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

// Link links key into ring, replacing a matching link when required by
// Linux. The caller needs Write on the ring and Link on the key.
func (ring RingID) Link(key KeyID) error {
	if ring <= 0 || key <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_LINK, int(key), int(ring), 0, 0)
	return os.NewSyscallError("keyctl link", err)
}

// Unlink removes the direct link to key from ring. Other links keep the key
// available. Linux can collect it after its last reference disappears.
func (ring RingID) Unlink(key KeyID) error {
	if ring <= 0 || key <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_UNLINK, int(key), int(ring), 0, 0)
	return os.NewSyscallError("keyctl unlink", err)
}

// Move atomically transfers a direct link from ring to destination. Coordinate
// writers if the source link can be replaced between key selection and Move.
// Kernels that check identity return ENOENT if key is still live but its
// source link has been replaced.
// The original Linux 7.0 implementation matched by type, domain tag, and
// description and could remove the replacement and move the supplied key.
//
// It requires Write on both rings and Link on the key. Linux treats a move
// within the same ring as a no-op after looking up the IDs. A failed move
// leaves both rings' links intact.
func (ring RingID) Move(key KeyID, destination RingID, mode MoveMode) error {
	invalidMode := mode != MoveReplace && mode != MoveExclusive
	if ring <= 0 || key <= 0 || destination <= 0 || invalidMode {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_MOVE, int(key), int(ring), int(destination), int(mode))
	return os.NewSyscallError("keyctl move", err)
}

// Clear removes all direct links from ring in one operation. The caller
// needs Write permission. Other keyrings' links continue to retain their keys.
func (ring RingID) Clear() error {
	if ring <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_CLEAR, int(ring), 0, 0, 0)
	return os.NewSyscallError("keyctl clear", err)
}

// RestrictLinks installs Linux's permanent deny-all link restriction on ring.
// Existing links stay in place and may be removed. To prevent a requestor
// from caching newly constructed keys in the ring, remove its effective Write
// and SetAttr permissions on the ring. Set permissions on the keys themselves
// to control payload updates.
// The operation requires SetAttr and returns EEXIST if already restricted.
func (ring RingID) RestrictLinks() error {
	if ring <= 0 {
		return os.ErrInvalid
	}

	err := unix.KeyctlRestrictKeyring(int(ring), "", "")
	return os.NewSyscallError("keyctl restrict keyring", err)
}

func (ring RingID) add(kind Type, description string, payload []byte) (KeyID, error) {
	unnamedRing := kind == Ring && description == ""
	if ring <= 0 || !validKeyName(kind, description) || unnamedRing {
		return 0, os.ErrInvalid
	}

	id, err := unix.AddKey(string(kind), description, payload, int(ring))
	if err != nil {
		return 0, os.NewSyscallError("add_key", err)
	}

	return KeyID(id), nil //nolint:gosec // Linux key_serial_t is signed 32-bit.
}

func validKeyName(kind Type, description string) bool {
	return kind != "" && !strings.ContainsRune(string(kind), '\x00') && !strings.ContainsRune(description, '\x00')
}
