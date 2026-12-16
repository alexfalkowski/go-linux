//go:build linux

package mount

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// Fchroot changes the filesystem root used for path resolution to the open
// directory dir. It borrows dir for the call and leaves it caller-owned.
// Linux 7.3 or later and CAP_SYS_CHROOT in the caller's user namespace are
// required. The kernel uses the open directory even if its name has changed.
//
// The new root applies to every thread sharing the caller's filesystem
// context. Use a dedicated child process. The working directory and open
// files retain their existing references. Call os.Chdir("/") before using
// relative paths under the new root.
//
// Errors are wrapped in an *os.SyscallError. Nil dir matches os.ErrInvalid,
// and a closed dir matches os.ErrClosed. Kernel errno is preserved.
func Fchroot(dir *os.File) error {
	return os.NewSyscallError("fchroot", control(dir, fchroot))
}

// PivotRoot switches the mount namespace's root to newRoot and moves the old
// root to putOld. Both paths name directories. newRoot must be a mount point,
// and putOld must be reachable beneath it. The caller supplies CAP_SYS_ADMIN
// and appropriate propagation, ordinarily in a dedicated child started with
// a private mount namespace. The kernel follows symlinks.
//
// Linux updates root and working-directory references that point at the old
// root itself. Other working directories and open files can retain references
// into the old tree. Call os.Chdir("/") before using relative paths and use
// Unmount to detach the old root at its new location when ready. A failed pivot
// leaves the prior root in place. PivotRoot wraps errno in an *os.LinkError.
func PivotRoot(newRoot, putOld string) error {
	if err := unix.PivotRoot(newRoot, putOld); err != nil {
		return &os.LinkError{Op: "pivot_root", Old: putOld, New: newRoot, Err: err}
	}
	return nil
}

func fchroot(fd int) error {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return unix.ENOSYS
	}

	// Linux 7.3 defines syscall 472 on amd64 and arm64. x/sys v0.51 lacks
	// the binding. The kernel currently requires zero flags.
	const sysFchroot = 472
	_, _, errno := unix.Syscall(sysFchroot, uintptr(fd), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
