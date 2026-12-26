//go:build linux

package seccomp

import (
	"math"
	"os"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/file"
	"golang.org/x/sys/unix"
)

// FilePlacement selects where an injected file is installed in the target.
type FilePlacement uint8

// LowestAvailable lets Linux allocate the lowest unused target descriptor.
const LowestAvailable FilePlacement = 0

// ReplaceDescriptor installs the file at a specified target descriptor,
// closing any file already installed there. A slot reserved by a concurrent
// allocation can cause EBUSY.
const ReplaceDescriptor FilePlacement = 1

// FileFlags controls the descriptor flags of an injected file.
type FileFlags uint32

// InheritOnExec leaves close-on-exec clear on the injected descriptor.
const InheritOnExec FileFlags = 1 << 0

// notificationAddFile follows struct seccomp_notif_addfd in the Linux UAPI.
type notificationAddFile struct {
	id          NotificationID
	flags       uint32
	source      uint32
	target      uint32
	targetFlags uint32
}

// FileOptions controls file placement and descriptor flags in the target.
// The zero value selects the lowest available descriptor with close-on-exec.
type FileOptions struct {
	// Flags controls whether the target inherits the descriptor on exec.
	Flags FileFlags
	// Placement selects how Linux chooses the descriptor number.
	Placement FilePlacement
	// TargetDescriptor selects a slot, including zero, with ReplaceDescriptor.
	// Leave it zero with LowestAvailable.
	TargetDescriptor int
}

func (options FileOptions) addFileRequest(id NotificationID, flags uint32) (notificationAddFile, error) {
	if options.Flags&^InheritOnExec != 0 {
		return notificationAddFile{}, os.ErrInvalid
	}

	request := notificationAddFile{id: id, flags: flags}
	switch options.Placement {
	case LowestAvailable:
		if options.TargetDescriptor != 0 {
			return notificationAddFile{}, os.ErrInvalid
		}
	case ReplaceDescriptor:
		if options.TargetDescriptor < 0 || options.TargetDescriptor > math.MaxInt32 {
			return notificationAddFile{}, os.ErrInvalid
		}

		request.flags |= unix.SECCOMP_ADDFD_FLAG_SETFD
		request.target = uint32(options.TargetDescriptor)
	default:
		return notificationAddFile{}, os.ErrInvalid
	}
	if options.Flags&InheritOnExec == 0 {
		request.targetFlags = unix.O_CLOEXEC
	}
	return request, nil
}

// AddFile installs source in the waiting target and returns the target's
// descriptor number. The notification still needs a reply. A later reply
// failure, error reply, or listener close leaves the installed file in the
// target's descriptor table. The target owns that descriptor.
//
// The source is borrowed and stays caller-owned. Both descriptors share file
// offsets and status flags. Linux 7.4 also accepts path-only (O_PATH) files.
// AddFile can block while the target installs the
// file. Closing the listener does not cancel the operation. Invalid source
// or options match os.ErrInvalid, while a closed source matches os.ErrClosed.
// Kernel errors preserve errno, including ENOENT for a stale ID and ESRCH
// when the target disappears during installation. On error the result is -1.
func (listener *Listener) AddFile(id NotificationID, source *os.File, options FileOptions) (int, error) {
	return listener.addFile(id, source, options, 0)
}

// AddFileAndRespond installs source and uses the installed descriptor number
// as the intercepted syscall's result in one kernel operation. It skips the
// original syscall. After success, the notification needs no further reply.
//
// Source ownership, options, blocking behavior, and errors follow AddFile.
// If Linux rejects the installation in the target, a still-live notification
// can accept a reply. Coordinate operations for the same ID. Linux can reject
// an atomic request with EBUSY while another installation is queued.
//
// On kernels without the atomic installation interruption fix, including
// Linux 7.0, a signal that interrupts a queued installation can cause the
// target syscall to return success with descriptor 0 without installing a file.
func (listener *Listener) AddFileAndRespond(id NotificationID, source *os.File, options FileOptions) (int, error) {
	return listener.addFile(id, source, options, unix.SECCOMP_ADDFD_FLAG_SEND)
}

func (listener *Listener) addFile(id NotificationID, source *os.File, options FileOptions, flags uint32) (int, error) {
	const operation = "seccomp notification add file"
	if file.IsNilOrZero(source) {
		return -1, os.NewSyscallError(operation, os.ErrInvalid)
	}

	request, err := options.addFileRequest(id, flags)
	if err != nil {
		return -1, os.NewSyscallError(operation, err)
	}

	conn, err := source.SyscallConn()
	if err != nil {
		return -1, err
	}

	var (
		descriptor int
		ioctlErr   error
	)
	err = conn.Control(func(fd uintptr) {
		//nolint:gosec // Control supplies a live Linux file descriptor, which fits in uint32.
		request.source = uint32(fd)
		descriptor, ioctlErr = listener.ioctl(operation, unix.SECCOMP_IOCTL_NOTIF_ADDFD, unsafe.Pointer(&request))
	})
	if err != nil {
		return -1, os.NewSyscallError(operation, os.ErrClosed)
	}
	return descriptor, ioctlErr
}
