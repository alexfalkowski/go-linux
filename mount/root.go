//go:build linux

package mount

import (
	"os"

	"golang.org/x/sys/unix"
)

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
