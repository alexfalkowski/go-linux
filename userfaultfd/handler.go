//go:build linux

package userfaultfd

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Features is a Linux userfaultfd feature mask. Kernel reports may contain
// bits beyond the named features. Only ThreadID and ExactAddress are accepted by New.
type Features uint64

// ThreadID includes the faulting Linux thread ID in page-fault events.
const ThreadID Features = 1 << 8

// ExactAddress preserves the byte offset within the faulting page in events.
const ExactAddress Features = 1 << 11

// Operations is a Linux ioctl availability mask. Unnamed kernel bits are preserved.
type Operations uint64

// OpRegister and OpUnregister describe handler operations. OpWake, OpCopy,
// and OpZero describe resolution operations reported for a registration.
const (
	OpRegister Operations = 1 << iota
	OpUnregister
	OpWake
	OpCopy
	OpZero
)

// Capabilities reports the kernel's available features and handler operations.
// Available features include ones that were not requested or that New cannot enable.
type Capabilities struct {
	Features   Features
	Operations Operations
}

// Handler owns a user-mode-only userfaultfd. Its methods are safe for
// concurrent use. Readers compete for events. Do not copy a Handler after
// first use. A zero Handler's error-returning methods match os.ErrInvalid.
type Handler struct {
	file          *os.File
	registrations map[*Registration]struct{}
	capabilities  Capabilities
	// controlMu serializes ioctls with registration changes and close.
	controlMu sync.Mutex
	// eventMu keeps each nonblocking read and lookup atomic with map updates.
	// Map writers hold controlMu then eventMu. A reader needs either lock.
	eventMu sync.Mutex
}

// New creates an owned handler and negotiates the Linux userfaultfd API.
// Zero features requests page-aligned event offsets without thread IDs.
// Unknown or unimplemented input bits match os.ErrInvalid. Kernel negotiation
// and creation errors retain errno identity. The caller must close the handler
// on success. Creation sets close-on-exec and requires Go poll support.
func New(features Features) (*Handler, error) {
	if features & ^(ThreadID|ExactAddress) != 0 {
		return nil, os.ErrInvalid
	}
	flags := uintptr(unix.O_NONBLOCK | unix.O_CLOEXEC | userModeOnly)
	fd, _, errno := unix.Syscall(unix.SYS_USERFAULTFD, flags, 0, 0)
	if errno != 0 {
		return nil, os.NewSyscallError("userfaultfd", errno)
	}

	api := apiRequest{version: apiVersion, features: features}
	if err := ioctl(fd, ioctlAPI, unsafe.Pointer(&api)); err != nil {
		_ = unix.Close(int(fd))
		return nil, os.NewSyscallError("UFFDIO_API", err)
	}
	if api.version != apiVersion || api.features&features != features {
		_ = unix.Close(int(fd))
		return nil, os.NewSyscallError("UFFDIO_API", unix.EPROTO)
	}

	file := os.NewFile(fd, "userfaultfd")
	if err := file.SetReadDeadline(time.Time{}); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Handler{
		file: file, registrations: make(map[*Registration]struct{}),
		capabilities: Capabilities{Features: api.features, Operations: api.operations},
	}, nil
}

// Capabilities returns the negotiation snapshot, which remains available after
// Close. The zero handler returns a zero snapshot.
func (h *Handler) Capabilities() Capabilities {
	return h.capabilities
}

// FaultFlags is a native page-fault flag mask. Unnamed bits are preserved.
type FaultFlags uint64

// FaultWrite indicates that a write caused the fault.
const FaultWrite FaultFlags = 1

// Event describes one missing-page fault. Offsets are relative to Registration.
// Offset is page-aligned unless ExactAddress was enabled. PageOffset rounds
// Offset down to the system base-page size. For hugetlb mappings, round Offset
// down to the backing huge-page size and copy a multiple of that size.
// ThreadID is zero unless it was requested at creation.
type Event struct {
	Registration *Registration
	Flags        FaultFlags
	Offset       int
	PageOffset   int
	ThreadID     uint32
}

// ReadEvent consumes one fault record. It waits for a fault, a read deadline,
// or Close. It does not reserve the page. Another reader can resolve it, and
// an event's registration can be unregistered before resolution.
func (h *Handler) ReadEvent() (Event, error) {
	if h.file == nil {
		return Event{}, os.ErrInvalid
	}
	conn, err := h.file.SyscallConn()
	if err != nil {
		return Event{}, err
	}

	var event Event
	var readErr error
	err = conn.Read(func(fd uintptr) bool {
		h.eventMu.Lock()
		defer h.eventMu.Unlock()
		event, readErr = h.readEvent(int(fd))
		return !errors.Is(readErr, unix.EAGAIN)
	})
	if err != nil {
		return Event{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: pollError(err)}
	}
	if readErr != nil {
		return Event{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: readErr}
	}
	return event, nil
}

func (h *Handler) readEvent(fd int) (Event, error) {
	if h.registrations == nil {
		return Event{}, os.ErrClosed
	}
	var record [eventSize]byte
	n, err := unix.Read(fd, record[:])
	for err == unix.EINTR {
		n, err = unix.Read(fd, record[:])
	}
	if err != nil {
		return Event{}, err
	}
	if n == 0 {
		return Event{}, io.EOF
	}
	if n != len(record) || record[0] != pageFaultEvent {
		return Event{}, unix.EPROTO
	}

	address := binary.NativeEndian.Uint64(record[16:24])
	for registration := range h.registrations {
		if address >= registration.span.start && address-registration.span.start < registration.span.length {
			offset := int(address - registration.span.start) //nolint:gosec // The offset fits the registered Go slice.
			return Event{
				Registration: registration,
				Flags:        FaultFlags(binary.NativeEndian.Uint64(record[8:16])),
				Offset:       offset,
				PageOffset:   offset - offset%os.Getpagesize(),
				ThreadID:     binary.NativeEndian.Uint32(record[24:28]),
			}, nil
		}
	}
	return Event{}, unix.EPROTO
}

// SetReadDeadline affects pending and future ReadEvent calls. Zero clears the
// deadline. Expiry matches os.ErrDeadlineExceeded. It does not bound ioctls.
func (h *Handler) SetReadDeadline(deadline time.Time) error {
	if h.file == nil {
		return os.ErrInvalid
	}
	if err := h.file.SetReadDeadline(deadline); err != nil {
		return &os.PathError{Op: "deadline", Path: "userfaultfd", Err: pollError(err)}
	}
	return nil
}

// Close releases this handler's descriptor and interrupts its event readers
// with os.ErrClosed. Linux drops the registrations and releases fault waiters
// when the last reference to the userfaultfd is closed. If a forked child
// retains an inherited descriptor, unregister while the handler is open or
// arrange for the child to close, exec, or exit before relying on that release.
// The caller owns the mappings and must join their users before unmapping or
// resizing them. Repeated Close matches os.ErrClosed.
func (h *Handler) Close() error {
	h.controlMu.Lock()
	if err := h.stateError(); err != nil {
		h.controlMu.Unlock()
		return err
	}
	h.retireRegistrations()
	h.controlMu.Unlock()

	return h.file.Close()
}

// Caller holds controlMu. A nil map retires all tokens and marks a live
// handler closed to both readers and control operations.
func (h *Handler) retireRegistrations() {
	h.eventMu.Lock()
	h.registrations = nil
	h.eventMu.Unlock()
}

func (h *Handler) stateError() error {
	if h.file == nil {
		return os.ErrInvalid
	}
	if h.registrations == nil {
		return os.ErrClosed
	}
	return nil
}

// Caller holds controlMu. Close cannot race a control operation, and the callback
// keeps the descriptor private and live for the duration of the ioctl.
func (h *Handler) ioctl(request uintptr, data unsafe.Pointer) error {
	conn, err := h.file.SyscallConn()
	if err != nil {
		return err
	}
	var callErr error
	if err := conn.Control(func(fd uintptr) {
		callErr = ioctl(fd, request, data)
	}); err != nil {
		return err
	}
	return callErr
}

func pollError(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return err
	}
	// RawConn.Read and the deadline setter can return the private poll close
	// error. Polling is required at construction, so closing is the remaining case.
	return os.ErrClosed
}
