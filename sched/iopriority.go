//go:build linux

package sched

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// GetIOPriority reports the calling thread's configured I/O priority.
func GetIOPriority() (IOPriority, error) {
	return getIOPriority(ioThread, 0)
}

// SetIOPriority sets the calling thread's configured I/O priority. Keep a
// thread-affine worker on a dedicated locked goroutine until it exits. Other
// threads sharing the same Linux I/O context also observe the change.
func SetIOPriority(priority IOPriority) error {
	return setIOPriority(ioThread, 0, priority)
}

// IOClass is a Linux block I/O priority class. Reads preserve unknown classes.
type IOClass uint8

// IODefault lets Linux derive priority from the thread's CPU scheduling.
const IODefault IOClass = 0

// IORealTime gives preferential service on supporting I/O schedulers.
const IORealTime IOClass = 1

// IOBestEffort selects best-effort service.
const IOBestEffort IOClass = 2

// IOIdle selects idle service on supporting I/O schedulers.
const IOIdle IOClass = 3

// IOPriority holds block I/O priority. The zero value selects [IODefault].
// Reads preserve the encoded class, level, and hint.
type IOPriority struct {
	// Hint is the ten-bit Linux I/O hint. Its effect depends on the device.
	// Updates with [IODefault] require hint zero.
	Hint uint16

	// Class selects the I/O scheduling class. Zero selects [IODefault].
	Class IOClass

	// Level ranges from 0 (highest priority) to 7 for [IORealTime] and
	// [IOBestEffort]. Updates with [IODefault] or [IOIdle] require level zero.
	Level uint8
}

// GetIOPriority reports thread's configured I/O priority. An invalid ID
// matches [os.ErrInvalid].
func (thread ThreadID) GetIOPriority() (IOPriority, error) {
	if !thread.valid() {
		return IOPriority{}, os.NewSyscallError("ioprio_get", os.ErrInvalid)
	}

	return getIOPriority(ioThread, int(thread))
}

// SetIOPriority sets thread's configured I/O priority. An invalid ID matches
// [os.ErrInvalid]. Keep the thread alive throughout the operation.
func (thread ThreadID) SetIOPriority(priority IOPriority) error {
	if !thread.valid() {
		return os.NewSyscallError("ioprio_set", os.ErrInvalid)
	}

	return setIOPriority(ioThread, int(thread), priority)
}

// ProcessGroupID is a positive Linux process-group ID in the caller's PID
// namespace. It can be reused after the group exits.
type ProcessGroupID int

// GetIOPriority returns the smallest packed effective I/O priority among
// accessible threads in group. Linux compares class, then hint, then level.
// An invalid ID matches [os.ErrInvalid].
func (group ProcessGroupID) GetIOPriority() (IOPriority, error) {
	if group <= 0 || group > math.MaxInt32 {
		return IOPriority{}, os.NewSyscallError("ioprio_get", os.ErrInvalid)
	}

	return getIOPriority(ioProcessGroup, int(group))
}

// SetIOPriority applies priority to the threads in group. Linux may update
// some threads before returning an error. An invalid ID matches [os.ErrInvalid].
func (group ProcessGroupID) SetIOPriority(priority IOPriority) error {
	if group <= 0 || group > math.MaxInt32 {
		return os.NewSyscallError("ioprio_set", os.ErrInvalid)
	}

	return setIOPriority(ioProcessGroup, int(group), priority)
}

// Linux v7.0 include/uapi/linux/ioprio.h. x/sys provides the syscall numbers.
const (
	ioThread       = 1
	ioProcessGroup = 2
	ioClassShift   = 13
	ioClassMask    = 7
	ioHintShift    = 3
	ioLevelMask    = (1 << ioHintShift) - 1
	ioHintMask     = (1 << (ioClassShift - ioHintShift)) - 1
)

func getIOPriority(scope, id int) (IOPriority, error) {
	value, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, uintptr(scope), uintptr(id), 0)
	if errno != 0 {
		return IOPriority{}, os.NewSyscallError("ioprio_get", errno)
	}

	return IOPriority{
		Class: IOClass((value >> ioClassShift) & ioClassMask),
		Level: uint8(value & ioLevelMask),
		Hint:  uint16((value >> ioHintShift) & ioHintMask),
	}, nil
}

func setIOPriority(scope, id int, priority IOPriority) error {
	validEncoding := priority.Class <= IOIdle && priority.Level <= ioLevelMask && priority.Hint <= ioHintMask
	allowsLevel := priority.Class == IORealTime || priority.Class == IOBestEffort
	validLevel := allowsLevel || priority.Level == 0
	validHint := priority.Class != IODefault || priority.Hint == 0
	if !validEncoding || !validLevel || !validHint {
		return os.NewSyscallError("ioprio_set", os.ErrInvalid)
	}

	value := uintptr(priority.Class)<<ioClassShift | uintptr(priority.Hint)<<ioHintShift | uintptr(priority.Level)
	_, _, errno := unix.Syscall(unix.SYS_IOPRIO_SET, uintptr(scope), uintptr(id), value)
	if errno != 0 {
		return os.NewSyscallError("ioprio_set", errno)
	}
	return nil
}
