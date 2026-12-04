//go:build linux

package userfaultfd

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux 7.0 userfaultfd UAPI. x/sys provides the syscall numbers, but does
// not define these ioctl payloads. Supported architectures use asm-generic ioctl encoding.
const (
	apiVersion      = 0xaa
	userModeOnly    = 1
	registerMissing = 1
	pageFaultEvent  = 0x12
	eventSize       = 32

	ioctlRead  = 2 << 30
	ioctlWrite = 1 << 30
	ioctlType  = apiVersion << 8

	ioctlAPI        = ioctlRead | ioctlWrite | ioctlType | 0x3f | unsafe.Sizeof(apiRequest{})<<16
	ioctlRegister   = ioctlRead | ioctlWrite | ioctlType | unsafe.Sizeof(registerRequest{})<<16
	ioctlUnregister = ioctlRead | ioctlType | 0x01 | unsafe.Sizeof(addressRange{})<<16
	ioctlWake       = ioctlRead | ioctlType | 0x02 | unsafe.Sizeof(addressRange{})<<16
	ioctlCopy       = ioctlRead | ioctlWrite | ioctlType | 0x03 | unsafe.Sizeof(copyRequest{})<<16
	ioctlZero       = ioctlRead | ioctlWrite | ioctlType | 0x04 | unsafe.Sizeof(zeroRequest{})<<16
)

type apiRequest struct {
	version    uint64
	features   Features
	operations Operations
}

type addressRange struct {
	start  uint64
	length uint64
}

func (r addressRange) overlaps(other addressRange) bool {
	return r.start < other.start+other.length && other.start < r.start+r.length
}

type registerRequest struct {
	span       addressRange
	mode       uint64
	operations Operations
}

type copyRequest struct {
	destination uint64
	source      uint64
	length      uint64
	mode        ResolutionFlags
	copied      int64
}

type zeroRequest struct {
	span   addressRange
	mode   ResolutionFlags
	zeroed int64
}

func ioctl(fd, request uintptr, data unsafe.Pointer) error {
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, fd, request, uintptr(data))
	if errno != 0 {
		return errno
	}
	return nil
}

// resolutionResult retains byte progress even when the ioctl returns EAGAIN.
// A negative result is a Linux errno, not a byte count.
func resolutionResult(op string, count int64, err error) (int, error) {
	if count < 0 {
		if err == nil {
			err = unix.Errno(-count)
		}
		count = 0
	}
	if err != nil {
		return int(count), os.NewSyscallError(op, err)
	}
	return int(count), nil
}
