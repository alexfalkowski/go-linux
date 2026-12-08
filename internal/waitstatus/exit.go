//go:build linux

// Package waitstatus decodes Linux child exit records for process and pidfd.
package waitstatus

import (
	"encoding/binary"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	childExited = 1 // CLD_EXITED
	childKilled = 2 // CLD_KILLED
	childDumped = 3 // CLD_DUMPED
)

// IsTerminal reports whether the Linux SIGCHLD code represents a child exit.
func IsTerminal(code int32) bool {
	switch code {
	case childExited, childKilled, childDumped:
		return true
	default:
		return false
	}
}

// Decode reads the SIGCHLD member of a successful waitid(WEXITED) result.
func Decode(info *unix.Siginfo) Exit {
	// x/sys leaves the siginfo union opaque. Its pid, uid, and status fields
	// start at the union, aligned after the three-int header on amd64 and arm64.
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/asm-generic/siginfo.h
	offset := 12 + int(unsafe.Sizeof(uintptr(0)))/8*4
	data := unsafe.Slice((*byte)(unsafe.Pointer(info)), int(unsafe.Sizeof(*info)))
	pid := int(binary.NativeEndian.Uint32(data[offset : offset+4]))
	if pid == 0 {
		return Exit{}
	}

	status := int(binary.NativeEndian.Uint32(data[offset+8 : offset+12]))
	if info.Code == childExited {
		return Exit{PID: pid, Code: status}
	}

	return Exit{PID: pid, Code: -1, Signal: syscall.Signal(status), CoreDump: info.Code == childDumped}
}

// Exit holds the child PID and status from a WEXITED record.
type Exit struct {
	// PID identifies the reaped child. Zero means no exit was ready.
	PID int
	// Code is the normal exit code or -1 for a signal termination.
	Code int
	// Signal is the terminating signal or zero for normal exit.
	Signal syscall.Signal
	// CoreDump preserves Linux's CLD_DUMPED distinction.
	CoreDump bool
}
