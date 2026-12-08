//go:build linux

package mount

import (
	"os"

	"github.com/alexfalkowski/go-linux/v7/internal/nsfd"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"golang.org/x/sys/unix"
)

// SetPropagation changes propagation at the mount root resolved by path.
// Pass exactly one of Shared, Slave, Private, or Unbindable. MountTree also
// changes its child mounts. A Slave request can leave a mount private if there
// is no master. Linux applies its propagation rules to peer and master groups.
//
// A nil dir selects the current working directory. An empty path selects dir
// itself and requires a nonnil dir. Nonempty paths follow kernel symlink and
// automount defaults. The operation borrows dir and preserves Linux errno.
func SetPropagation(dir *os.File, path string, propagation Propagation, scope AttributeScope) error {
	if !validPropagation(propagation) {
		return &os.PathError{Op: "mount_setattr", Path: path, Err: os.ErrInvalid}
	}

	return setMountAttributes(dir, path, path, scope, &unix.MountAttr{Propagation: uint64(propagation)})
}

// AtimeMode selects a per-mount access-time policy.
type AtimeMode uint8

// KeepAtime preserves the access-time policy.
const KeepAtime AtimeMode = 0

// RelativeAtime updates access times relative to modification/change times
// and the kernel's daily refresh interval (MOUNT_ATTR_RELATIME).
const RelativeAtime AtimeMode = 1

// NoAtime disables access-time updates (MOUNT_ATTR_NOATIME).
const NoAtime AtimeMode = 2

// StrictAtime requests traditional access-time updates (MOUNT_ATTR_STRICTATIME).
const StrictAtime AtimeMode = 3

// DirectoryAtimeMode controls the separate nodiratime override.
type DirectoryAtimeMode uint8

// KeepDirectoryAtime preserves the directory override.
const KeepDirectoryAtime DirectoryAtimeMode = 0

// UpdateDirectoryAtime clears nodiratime so directories follow the access-time
// policy, including NoAtime if selected.
const UpdateDirectoryAtime DirectoryAtimeMode = 1

// NoDirectoryAtime disables directory access-time updates (MOUNT_ATTR_NODIRATIME).
const NoDirectoryAtime DirectoryAtimeMode = 2

// AtimeChange sets access-time policies in one mount_setattr call.
// Zero preserves both policies on the named mount.
type AtimeChange struct {
	// Mode selects the access-time policy.
	Mode AtimeMode
	// Directory selects the independent directory override.
	Directory DirectoryAtimeMode
	// Scope selects MountOnly or MountTree.
	Scope AttributeScope
}

// SetAtime applies access-time policies to this mount or tree. Unknown modes
// and scopes match os.ErrInvalid. Existing restrictions and propagation are
// preserved. Kernel policy and the handle's lifetime rules apply.
func (h *Handle) SetAtime(change AtimeChange) error {
	invalidMode := change.Mode > StrictAtime
	invalidDirectory := change.Directory > NoDirectoryAtime
	if invalidMode || invalidDirectory {
		return &os.PathError{Op: "mount_setattr", Path: "mount", Err: os.ErrInvalid}
	}

	var attr unix.MountAttr
	if change.Mode != KeepAtime {
		attr.Attr_clr = unix.MOUNT_ATTR__ATIME
	}
	switch change.Mode {
	case NoAtime:
		attr.Attr_set = unix.MOUNT_ATTR_NOATIME
	case StrictAtime:
		attr.Attr_set = unix.MOUNT_ATTR_STRICTATIME
	}
	switch change.Directory {
	case UpdateDirectoryAtime:
		attr.Attr_clr |= unix.MOUNT_ATTR_NODIRATIME
	case NoDirectoryAtime:
		attr.Attr_set |= unix.MOUNT_ATTR_NODIRATIME
	}

	return h.setAttributes(change.Scope, &attr)
}

// SetPropagation changes this mount's propagation. It accepts the same modes
// and scopes as SetPropagation and uses the existing mount reference.
func (h *Handle) SetPropagation(propagation Propagation, scope AttributeScope) error {
	if !validPropagation(propagation) {
		return &os.PathError{Op: "mount_setattr", Path: "mount", Err: os.ErrInvalid}
	}

	return h.setAttributes(scope, &unix.MountAttr{Propagation: uint64(propagation)})
}

// SetIDMap applies a user namespace's UID and GID mappings to a detached mount
// before its first attachment. MountTree also applies the mapping to child
// mounts. Pass a nonnil user namespace handle. The call borrows it and the
// mount keeps its mapping after the handle closes. The filesystem must
// support ID-mapped mounts and Linux requires privileges over both the
// filesystem and user namespace. Existing mappings cannot be replaced or
// cleared by this operation. Linux errors preserve errno identity.
func (h *Handle) SetIDMap(user *namespace.Handle, scope AttributeScope) error {
	const op = "mount_setattr"
	if user == nil || scope > MountTree {
		return &os.PathError{Op: op, Path: "mount", Err: os.ErrInvalid}
	}

	file := (*nsfd.Handle)(user).File()
	return fileControl(h.file, op, "mount", func(fd int) error {
		return control(file, func(userFD int) error {
			kind, err := unix.IoctlRetInt(userFD, unix.NS_GET_NSTYPE)
			if err != nil {
				return err
			}
			if kind != unix.CLONE_NEWUSER {
				return os.ErrInvalid
			}

			attr := unix.MountAttr{
				Attr_set:  unix.MOUNT_ATTR_IDMAP,
				Userns_fd: uint64(userFD), //nolint:gosec // The protected descriptor is nonnegative.
			}
			return unix.MountSetattr(fd, "", mountAttributeFlags("", scope), &attr)
		})
	})
}

func (h *Handle) setAttributes(scope AttributeScope, attr *unix.MountAttr) error {
	return setMountAttributes(h.file, "", "mount", scope, attr)
}

func validPropagation(propagation Propagation) bool {
	switch propagation {
	case Shared, Slave, Private, Unbindable:
		return true
	default:
		return false
	}
}

func setMountAttributes(dir *os.File, path, target string, scope AttributeScope, attr *unix.MountAttr) error {
	const op = "mount_setattr"
	missingDirectory := path == "" && dir == nil
	if missingDirectory || scope > MountTree {
		return &os.PathError{Op: op, Path: target, Err: os.ErrInvalid}
	}

	flags := mountAttributeFlags(path, scope)
	return directoryControl(dir, op, target, func(fd int) error {
		return unix.MountSetattr(fd, path, flags, attr)
	})
}

func mountAttributeFlags(path string, scope AttributeScope) uint {
	var flags uint
	if path == "" {
		flags |= unix.AT_EMPTY_PATH
	}
	if scope == MountTree {
		flags |= unix.AT_RECURSIVE
	}
	return flags
}
