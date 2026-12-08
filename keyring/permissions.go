//go:build linux

package keyring

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// Rights is the bit mask for one class of Linux key permissions. Zero grants
// no rights to that class.
type Rights uint8

// View permits reading key metadata.
const View Rights = 1 << 0

// Read permits reading a payload or a ring's links when the key type allows it.
const Read Rights = 1 << 1

// Write permits updating a payload or changing a ring's links.
const Write Rights = 1 << 2

// Search permits finding the key and, for a ring, searching its links.
const Search Rights = 1 << 3

// Link permits attaching the key to a ring.
const Link Rights = 1 << 4

// SetAttr permits setting ownership or permissions, subject to kernel checks.
const SetAttr Rights = 1 << 5

// AllRights combines the rights defined on the Linux baseline.
const AllRights = View | Read | Write | Search | Link | SetAttr

// Permissions supplies rights for the Linux possessor, owner, group, and other
// classes. The zero value clears all four classes when passed to SetPermissions.
type Permissions struct {
	// Possessor adds rights when the calling thread possesses the key.
	Possessor Rights
	// Owner applies when the caller's filesystem UID owns the key.
	Owner Rights
	// Group applies to a nonowner in the key's group when this mask is nonzero.
	// A zero mask gives those group members the rights in Other.
	Group Rights
	// Other applies when neither the owner nor group class applies.
	Other Rights
}

// SetPermissions replaces the permission mask. Unknown input bits return
// os.ErrInvalid. Changing Search can change which callers possess the key.
func (key KeyID) SetPermissions(permissions Permissions) error {
	rights := permissions.Possessor | permissions.Owner | permissions.Group | permissions.Other
	if key <= 0 || rights&^AllRights != 0 {
		return os.ErrInvalid
	}

	mask := uint32(permissions.Possessor)<<24 | uint32(permissions.Owner)<<16 |
		uint32(permissions.Group)<<8 | uint32(permissions.Other)
	err := unix.KeyctlSetperm(int(key), mask)
	return os.NewSyscallError("keyctl set permissions", err)
}

// KeepID leaves the UID or GID unchanged in [KeyID.ChangeOwner].
const KeepID uint32 = math.MaxUint32

// ChangeOwner sets the key's UID and GID in the caller's user namespace.
// Pass KeepID for either field to leave it unchanged. Linux checks permissions,
// group membership, privileges, and key quota for the change.
func (key KeyID) ChangeOwner(uid, gid uint32) error {
	if key <= 0 {
		return os.ErrInvalid
	}

	_, err := unix.KeyctlInt(unix.KEYCTL_CHOWN, int(key), int(uid), int(gid), 0)
	return os.NewSyscallError("keyctl change owner", err)
}
