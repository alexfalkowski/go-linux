//go:build linux

package process

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// IsChildSubreaper reports whether the calling process has its child-subreaper
// flag set. A PID namespace's PID 1 adopts orphans even when this returns false.
func IsChildSubreaper() (bool, error) {
	var state int32
	// PR_GET_CHILD_SUBREAPER writes a Linux int through prctl's second argument.
	// Keep the pointer conversion at the syscall because unix.Prctl takes a value.
	_, _, errno := syscall.Syscall6(unix.SYS_PRCTL, unix.PR_GET_CHILD_SUBREAPER, uintptr(unsafe.Pointer(&state)), 0, 0, 0, 0)
	if errno != 0 {
		return false, os.NewSyscallError("prctl(PR_GET_CHILD_SUBREAPER)", errno)
	}
	return state != 0, nil
}

// EnableChildSubreaper makes the calling process eligible to adopt orphaned
// descendants in its PID namespace. The kernel chooses the nearest living
// ancestor marked as a subreaper, falling back to namespace init.
//
// The flag is shared by all threads, survives exec, and starts clear in newly
// created child processes. Repeated calls leave it enabled.
func EnableChildSubreaper() error {
	return os.NewSyscallError("prctl(PR_SET_CHILD_SUBREAPER)", unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
}

// DisableChildSubreaper clears the calling process's child-subreaper flag.
// Previously adopted children stay with the process. PID namespace init still
// adopts orphans in its namespace. Repeated calls leave the flag disabled.
func DisableChildSubreaper() error {
	return os.NewSyscallError("prctl(PR_SET_CHILD_SUBREAPER)", unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 0, 0, 0, 0))
}
