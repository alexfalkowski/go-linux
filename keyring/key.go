//go:build linux

package keyring

import (
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Type is a Linux key type name. Availability and operations depend on the
// running kernel. The zero value is invalid when adding or searching.
type Type string

// User selects a key with a caller-readable opaque payload.
const User Type = "user"

// Logon selects an opaque key whose payload Linux exposes only to kernel
// consumers. Linux requires a description with a nonempty prefix and colon.
const Logon Type = "logon"

// Ring selects keyrings when searching. Use [RingID.New] to create one.
const Ring Type = "keyring"

// Description is the metadata returned by Linux for a key or ring.
type Description struct {
	// Type is the kernel key type name.
	Type Type
	// Name is the complete key description, which can contain semicolons.
	Name string
	// UID is the owner as mapped into the caller's user namespace.
	UID uint32
	// GID is the group as mapped into the caller's user namespace.
	GID uint32
	// Permissions preserves the kernel mask, including unrecognized rights.
	Permissions Permissions
}

// KeyID identifies a Linux key, including a keyring when used as a key.
// Zero is invalid. Copying the ID does not retain a reference to the key.
type KeyID int32

// Describe reads key metadata using View permission. Payload bytes are
// separate. Concurrent ownership or permission changes can affect the result.
func (key KeyID) Describe() (Description, error) {
	if key <= 0 {
		return Description{}, os.ErrInvalid
	}

	text, err := unix.KeyctlString(unix.KEYCTL_DESCRIBE, int(key))
	if err != nil {
		return Description{}, os.NewSyscallError("keyctl describe", err)
	}

	return parseDescription(text)
}

// Read returns a complete payload snapshot in caller-owned memory. For types
// that support reading, Linux accepts either Read permission or possession.
// A caller possesses a [User] key it can search for through its credential keyrings.
// For a keyring the native payload is an array of native-endian int32 serials.
// Repeated concurrent growth can produce EAGAIN with no partial payload.
func (key KeyID) Read() ([]byte, error) {
	if key <= 0 {
		return nil, os.ErrInvalid
	}

	var payload []byte
	for range 8 {
		length, err := unix.KeyctlBuffer(unix.KEYCTL_READ, int(key), payload, 0)
		if err != nil {
			return nil, os.NewSyscallError("keyctl read", err)
		}
		if length <= len(payload) {
			return payload[:length:length], nil
		}

		payload = make([]byte, length)
	}
	return nil, os.NewSyscallError("keyctl read", unix.EAGAIN)
}

// Update replaces the payload using the key type's native update operation.
// It requires Write permission. The kernel copies the supplied bytes during
// the call. The caller can reuse the slice after the call returns.
// A successful update of a [User] or [Logon] key clears its timeout.
func (key KeyID) Update(payload []byte) error {
	if key <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlBuffer(unix.KEYCTL_UPDATE, int(key), payload, 0)
	return os.NewSyscallError("keyctl update", err)
}

// Revoke disables the key for all holders and schedules kernel cleanup.
// Linux applies its own authorization and lifetime checks.
func (key KeyID) Revoke() error {
	if key <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_REVOKE, int(key), 0, 0, 0)
	return os.NewSyscallError("keyctl revoke", err)
}

// Invalidate makes the key unavailable to all holders and schedules removal
// of its links. Linux checks Search permission and can collect it asynchronously.
func (key KeyID) Invalidate() error {
	if key <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_INVALIDATE, int(key), 0, 0, 0)
	return os.NewSyscallError("keyctl invalidate", err)
}

// SetTimeout sets the key's lifetime relative to the kernel's current wall
// time, with one-second precision. Supply whole seconds in the uint32 range.
// Zero clears the expiry. The operation requires SetAttr permission or
// authority to instantiate the key. Expiry affects all links. Linux can
// report EKEYEXPIRED before it asynchronously collects the key and links.
//
// A payload update on a [User] or [Logon] key clears its timeout. To enforce
// a deadline, finish payload updates and remove untrusted callers' effective
// Write and SetAttr permissions on the key before setting the timeout.
func (key KeyID) SetTimeout(timeout time.Duration) error {
	if key <= 0 || !validKeyTimeout(timeout) {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_SET_TIMEOUT, int(key), int(timeout/time.Second), 0, 0)
	return os.NewSyscallError("keyctl set timeout", err)
}

// SecurityLabel reads the key's label from the Linux Security Module. An
// empty result with no error means the kernel returned no label. The
// operation requires View permission or authority to instantiate the key.
func (key KeyID) SecurityLabel() (string, error) {
	if key <= 0 {
		return "", os.ErrInvalid
	}

	label, err := unix.KeyctlString(unix.KEYCTL_GET_SECURITY, int(key))
	if err != nil {
		return "", os.NewSyscallError("keyctl get security", err)
	}
	return label, nil
}

func parseDescription(text string) (Description, error) {
	fields := strings.SplitN(text, ";", 5)
	if len(fields) != 5 || fields[0] == "" {
		return Description{}, os.NewSyscallError("keyctl describe", unix.EPROTO)
	}

	// Linux prints unsigned UID and GID bit patterns with %d.
	uid, err := strconv.ParseInt(fields[1], 10, 32)
	if err != nil {
		return Description{}, os.NewSyscallError("keyctl describe", unix.EPROTO)
	}

	gid, err := strconv.ParseInt(fields[2], 10, 32)
	if err != nil {
		return Description{}, os.NewSyscallError("keyctl describe", unix.EPROTO)
	}

	mask, err := strconv.ParseUint(fields[3], 16, 32)
	if err != nil {
		return Description{}, os.NewSyscallError("keyctl describe", unix.EPROTO)
	}

	uidBits, gidBits := uint32(uid), uint32(gid) //nolint:gosec // The signed text fields carry unsigned Linux ID bit patterns.
	return Description{
		Type: Type(fields[0]),
		Name: fields[4],
		UID:  uidBits,
		GID:  gidBits,
		Permissions: Permissions{
			Possessor: Rights((mask >> 24) & 0xff),
			Owner:     Rights((mask >> 16) & 0xff),
			Group:     Rights((mask >> 8) & 0xff),
			Other:     Rights(mask & 0xff),
		},
	}, nil
}

func validKeyTimeout(timeout time.Duration) bool {
	return timeout >= 0 && timeout%time.Second == 0 && timeout/time.Second <= math.MaxUint32
}
