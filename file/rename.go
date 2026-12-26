//go:build linux

package file

import (
	"os"

	"golang.org/x/sys/unix"
)

// Rename moves or exchanges directory entries through [renameat2(2)].
// Relative names use the current working directory. Use [RenameAt] to
// resolve either name from an open directory. Final symlinks are moved
// or exchanged themselves, without following them.
//
// Values outside the named modes match os.ErrInvalid before lookup.
// Errors are os.LinkError values preserving errno and both supplied names.
// Filesystem support, permissions, and cross-mount failures remain observable;
// there is no emulation with separate existence checks or multiple renames.
// Whiteout modes require filesystem support and permission to create a whiteout.
// Success updates the directory entries atomically. Durability requires
// separate synchronization, and later lookups can observe further changes.
//
// [renameat2(2)]: https://man7.org/linux/man-pages/man2/rename.2.html
func Rename(oldName, newName string, mode RenameMode) error {
	if !mode.valid() {
		return &os.LinkError{Op: "renameat2", Old: oldName, New: newName, Err: os.ErrInvalid}
	}

	if err := unix.Renameat2(unix.AT_FDCWD, oldName, unix.AT_FDCWD, newName, uint(mode)); err != nil {
		return &os.LinkError{Op: "renameat2", Old: oldName, New: newName, Err: err}
	}
	return nil
}

// RenameAt is like [Rename] but resolves each relative name from its
// corresponding directory. Absolute names ignore their anchors during lookup.
// Intermediate symlinks and .. can lead outside the supplied directories.
//
// Both directories remain caller-owned. Invalid modes match os.ErrInvalid
// before either directory is borrowed. Nil or zero directories match
// os.ErrInvalid, and closed directories match os.ErrClosed.
func RenameAt(oldDir *os.File, oldName string, newDir *os.File, newName string, mode RenameMode) error {
	if !mode.valid() || IsNilOrZero(oldDir) {
		return &os.LinkError{Op: "renameat2", Old: oldName, New: newName, Err: os.ErrInvalid}
	}

	borrowDestination := func(oldFD int) error {
		if IsNilOrZero(newDir) {
			return os.ErrInvalid
		}
		rename := func(newFD int) error {
			return unix.Renameat2(oldFD, oldName, newFD, newName, uint(mode))
		}
		return control(newDir, rename)
	}
	if err := control(oldDir, borrowDestination); err != nil {
		return &os.LinkError{Op: "renameat2", Old: oldName, New: newName, Err: err}
	}
	return nil
}

// RenameMode selects one of the named renameat2 operations.
type RenameMode uint32

func (mode RenameMode) valid() bool {
	switch mode {
	case Replace, NoReplace, Exchange, Whiteout, WhiteoutNoReplace:
		return true
	default:
		return false
	}
}

// Replace atomically replaces an existing destination, as in os.Rename.
const Replace RenameMode = 0

// NoReplace fails with EEXIST if the destination exists (RENAME_NOREPLACE).
const NoReplace RenameMode = unix.RENAME_NOREPLACE

// Exchange atomically swaps two existing entries, which may have different
// types (RENAME_EXCHANGE). Both names must exist.
const Exchange RenameMode = unix.RENAME_EXCHANGE

// Whiteout moves the source and atomically creates a whiteout at its old
// name (RENAME_WHITEOUT). The destination can be replaced, as with Replace.
// If both names already refer to the same inode, the operation succeeds as a no-op.
const Whiteout RenameMode = unix.RENAME_WHITEOUT

// WhiteoutNoReplace creates a whiteout as in Whiteout and returns EEXIST if
// the destination exists. Neither entry changes on that conflict.
const WhiteoutNoReplace RenameMode = unix.RENAME_WHITEOUT | unix.RENAME_NOREPLACE
