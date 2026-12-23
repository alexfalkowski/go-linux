//go:build linux

package landlock

import (
	"os"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"golang.org/x/sys/unix"
)

// Permission selects a category of operations restricted by a Landlock domain.
type Permission uint64

// NamespaceUse restricts creation, entry and acquisition of namespace references.
const NamespaceUse Permission = 1 << 0

// CapabilityUse restricts exercise of capabilities without changing the thread's sets.
const CapabilityUse Permission = 1 << 1

// Linux 7.4 include/uapi/linux/landlock.h, enum landlock_rule_type.
const (
	ruleNamespace  = 3
	ruleCapability = 4
)

// AddNamespaces allows use of the specified namespace types under NamespaceUse.
// Operations requiring capabilities must also pass any capability restrictions.
// Empty, unknown or unhandled selections match os.ErrInvalid.
func (ruleset *Ruleset) AddNamespaces(types namespace.Type) error {
	return ruleset.addNamespaces(types, 0)
}

// QuietNamespaceDenials suppresses audit records for denials attributed to
// this layer for the selected namespace types. It grants no access and leaves
// tracepoints unchanged. The same validation as AddNamespaces applies.
func (ruleset *Ruleset) QuietNamespaceDenials(types namespace.Type) error {
	return ruleset.addNamespaces(0, types)
}

func (ruleset *Ruleset) addNamespaces(allowed, quiet namespace.Type) error {
	const supported = namespace.Mount | namespace.Cgroup | namespace.IPC | namespace.Network | namespace.PID | namespace.Time | namespace.User | namespace.UTS
	if (allowed|quiet) & ^supported != 0 {
		return os.NewSyscallError("landlock_add_rule namespace", os.ErrInvalid)
	}
	return ruleset.addPermission(ruleNamespace, NamespaceUse, uint64(allowed), uint64(quiet))
}

// AddCapabilities allows use of the selected existing capabilities under
// CapabilityUse. It cannot grant privileges. Empty, unknown or unhandled
// selections match os.ErrInvalid.
func (ruleset *Ruleset) AddCapabilities(set capability.Set) error {
	return ruleset.addCapabilities(set, 0)
}

// QuietCapabilityDenials suppresses audit records for denials attributed to
// this layer for the selected capabilities. It grants no privileges and leaves
// tracepoints unchanged. The same validation as AddCapabilities applies.
func (ruleset *Ruleset) QuietCapabilityDenials(set capability.Set) error {
	return ruleset.addCapabilities(0, set)
}

func (ruleset *Ruleset) addCapabilities(allowed, quiet capability.Set) error {
	if allowed|quiet >= capability.CheckpointRestore<<1 {
		return os.NewSyscallError("landlock_add_rule capability", os.ErrInvalid)
	}
	return ruleset.addPermission(ruleCapability, CapabilityUse, uint64(allowed), uint64(quiet))
}

func (ruleset *Ruleset) addPermission(rule uintptr, permission Permission, allowed, quiet uint64) error {
	const op = "landlock_add_rule permission"
	if ruleset == nil || allowed|quiet == 0 || ruleset.permissions&permission == 0 {
		return os.NewSyscallError(op, os.ErrInvalid)
	}
	ruleset.mu.Lock()
	defer ruleset.mu.Unlock()

	// Both ABI 12 rule types carry permissions, allowed members and quiet members.
	attr := [3]uint64{uint64(permission), allowed, quiet}
	add := func(fd int) error {
		_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(fd), rule, uintptr(unsafe.Pointer(&attr)), 0, 0, 0)
		if errno != 0 {
			return errno
		}
		return nil
	}
	return ruleset.control(op, add)
}
