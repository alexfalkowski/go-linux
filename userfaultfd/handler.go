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
// bits beyond the named features. New accepts the named bits.
type Features uint64

// WriteProtectFaults requires kernel support for synchronous write-protect faults.
const WriteProtectFaults Features = 1 << 0

// ForkEvents reports independently owned child handlers when a process forks
// with registered mappings. Linux requires CAP_SYS_PTRACE in the initial user
// namespace to enable this feature, even for user-mode-only faults.
const ForkEvents Features = 1 << 1

// RemapEvents reports relocated registrations and preserves them across moves.
const RemapEvents Features = 1 << 2

// RemoveEvents reports page discard operations on registered mappings.
const RemoveEvents Features = 1 << 3

// MissingHugetlb requires support for missing faults on hugetlb mappings.
const MissingHugetlb Features = 1 << 4

// MissingShmem requires support for missing faults on shared-memory mappings.
const MissingShmem Features = 1 << 5

// UnmapEvents reports address ranges unmapped from registered mappings.
const UnmapEvents Features = 1 << 6

// ThreadID includes the faulting Linux thread ID in page-fault events.
const ThreadID Features = 1 << 8

// MinorHugetlb requires support for minor faults on hugetlb mappings.
const MinorHugetlb Features = 1 << 9

// MinorShmem requires support for minor faults on shared-memory mappings.
const MinorShmem Features = 1 << 10

// ExactAddress preserves the byte offset within the faulting page in events.
const ExactAddress Features = 1 << 11

// WriteProtectShmemHugetlb requires write protection on shmem and hugetlb mappings.
const WriteProtectShmemHugetlb Features = 1 << 12

// WriteProtectUnpopulated extends write protection to unpopulated anonymous
// pages. Shmem and hugetlb already protect unpopulated pages by default.
const WriteProtectUnpopulated Features = 1 << 13

const lifecycleEvents = ForkEvents | RemapEvents | RemoveEvents | UnmapEvents

// Operations is a Linux ioctl availability mask. Unnamed kernel bits are preserved.
type Operations uint64

// OpRegister reports that the handler can register ranges for fault handling.
const OpRegister Operations = 1 << 0

// OpUnregister reports that the handler can remove registrations.
const OpUnregister Operations = 1 << 1

// OpWake reports that a registration can wake faulting threads.
const OpWake Operations = 1 << 2

// OpCopy reports that a registration can resolve a fault by copying a page.
const OpCopy Operations = 1 << 3

// OpZero reports that a registration can resolve a fault with a zero-filled page.
const OpZero Operations = 1 << 4

// OpWriteProtect reports that a registration can set and clear write protection.
const OpWriteProtect Operations = 1 << 6

// OpContinue reports that a registration can map existing backing pages.
const OpContinue Operations = 1 << 7

// FaultFlags is a native page-fault flag mask. Unnamed bits are preserved.
type FaultFlags uint64

// FaultWrite indicates that a write caused the fault.
const FaultWrite FaultFlags = 1

// FaultWriteProtected identifies a write-protect fault. Clear protection to
// let faulting writes retry.
const FaultWriteProtected FaultFlags = 1 << 1

// FaultMinor identifies a minor fault. Continue maps the cached backing page.
const FaultMinor FaultFlags = 1 << 2

// Event describes one page fault. Offsets are relative to Registration. When
// neither FaultWriteProtected nor FaultMinor is set, the page is missing.
type Event struct {
	// Registration identifies the range at the time ReadEvent consumed the record.
	Registration *Registration
	// Flags reports the access and fault type, including unnamed kernel bits.
	Flags FaultFlags
	// Offset is the byte offset within Registration. It is page-aligned unless
	// ExactAddress was enabled. For hugetlb resolution, round down to the
	// backing huge-page size and use a length that is a multiple of that size.
	Offset int
	// PageOffset rounds Offset down to the system base-page size.
	PageOffset int
	// ThreadID is the faulting Linux thread ID, or zero unless ThreadID was requested.
	ThreadID uint32
}

// Capabilities reports the kernel's available features and handler operations.
// Available features include ones that were not requested or that New cannot enable.
type Capabilities struct {
	// Features is the kernel's mask of available features.
	Features Features
	// Operations is the kernel's mask of available handler operations.
	Operations Operations
}

// New creates an owned handler and negotiates the Linux userfaultfd API.
// Zero features requests page-aligned event offsets without thread IDs.
// Unknown or unimplemented input bits match os.ErrInvalid. If any requested
// feature is unavailable, New fails. Kernel errors retain errno identity.
// The caller must close the handler on success. Creation sets close-on-exec
// and requires Go poll support. Consume ForkEvents, RemapEvents, RemoveEvents,
// and UnmapEvents with [Handler.ReadNotification].
func New(features Features) (*Handler, error) {
	const supported = ThreadID | ExactAddress | MissingHugetlb | MissingShmem |
		WriteProtectFaults | WriteProtectShmemHugetlb | WriteProtectUnpopulated | MinorHugetlb | MinorShmem | lifecycleEvents
	if features & ^supported != 0 {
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

	file, err := adoptFaultFile(fd)
	if err != nil {
		return nil, err
	}

	return &Handler{
		file: file, registrations: make(map[*Registration]struct{}),
		capabilities: Capabilities{Features: api.features, Operations: api.operations},
		features:     features,
	}, nil
}

// Handler owns a user-mode-only userfaultfd. Its methods are safe for
// concurrent use. Readers compete for events. Do not copy a Handler after
// first use. A zero Handler's error-returning methods match os.ErrInvalid.
type Handler struct {
	file          *os.File
	registrations map[*Registration]struct{}
	capabilities  Capabilities
	features      Features
	// controlMu serializes ioctls with registration changes and close.
	controlMu sync.Mutex
	// eventMu keeps each nonblocking read and lookup atomic with map updates.
	// Map writers hold controlMu then eventMu. A reader needs either lock.
	eventMu sync.Mutex
}

// Capabilities returns the negotiation snapshot, which remains available after
// Close. The zero handler returns a zero snapshot.
func (h *Handler) Capabilities() Capabilities {
	return h.capabilities
}

// ReadEvent consumes one fault record. It waits for a fault, a read deadline,
// or Close. It does not reserve the page. Another reader can resolve it, and
// an event's registration can be unregistered before resolution.
// If fork or mapping events are enabled, ReadEvent returns EOPNOTSUPP without
// consuming a record. Use ReadNotification for those handlers.
func (h *Handler) ReadEvent() (Event, error) {
	if h.features&lifecycleEvents != 0 {
		h.eventMu.Lock()
		defer h.eventMu.Unlock()
		if h.registrations == nil {
			return Event{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: os.ErrClosed}
		}

		return Event{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: unix.EOPNOTSUPP}
	}

	notification, err := h.ReadNotification()
	return notification.Fault, err
}

// ReadNotification consumes one record in Linux delivery order. It waits for a
// fault, fork or mapping event, a read deadline, or Close. Reading a fork or
// mapping event lets its originating syscall proceed. Wait for that syscall to
// return before using the resulting local mapping. The caller owns each Child
// returned by a Fork event and must close it. Use one reader when processing
// order matters.
func (h *Handler) ReadNotification() (Notification, error) {
	if h.file == nil {
		return Notification{}, os.ErrInvalid
	}

	conn, err := h.file.SyscallConn()
	if err != nil {
		return Notification{}, err
	}

	var (
		notification Notification
		readErr      error
	)
	err = conn.Read(func(fd uintptr) bool {
		h.eventMu.Lock()
		defer h.eventMu.Unlock()
		notification, readErr = h.readNotification(int(fd))
		return !errors.Is(readErr, unix.EAGAIN)
	})
	if err != nil {
		return Notification{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: pollError(err)}
	}
	if readErr != nil {
		return Notification{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: readErr}
	}
	return notification, nil
}

// SetReadDeadline affects pending and future ReadEvent and ReadNotification calls.
// Zero clears the deadline. Expiry matches os.ErrDeadlineExceeded. It does not
// bound ioctls or mapping changes.
func (h *Handler) SetReadDeadline(deadline time.Time) error {
	return setFaultReadDeadline(h.file, deadline)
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

func (h *Handler) readNotification(fd int) (Notification, error) {
	if h.registrations == nil {
		return Notification{}, os.ErrClosed
	}

	var record [eventSize]byte
	if err := readFaultRecord(fd, &record); err != nil {
		return Notification{}, err
	}

	kind := NotificationKind(record[0])
	switch kind {
	case PageFault:
		fault, err := h.pageFault(&record)
		if err != nil {
			return Notification{}, err
		}

		return Notification{Kind: kind, Fault: fault}, nil
	case Fork:
		child, err := adoptChildHandler(&record)
		if err != nil {
			return Notification{}, err
		}

		return Notification{Kind: kind, Child: child}, nil
	default:
		mapping, err := decodeMappingEvent(kind, &record)
		if err != nil {
			return Notification{}, err
		}

		return Notification{Kind: kind, Mapping: mapping}, nil
	}
}

func (h *Handler) pageFault(record *[eventSize]byte) (Event, error) {
	address := binary.NativeEndian.Uint64(record[16:24])
	for registration := range h.registrations {
		start, length, stable := registration.tracked.Bounds()
		if stable && address >= start && address-start < length {
			offset := int(address - start) //nolint:gosec // The offset fits the registered range.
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

// Caller holds controlMu. A nil map retires all tokens and marks a live
// handler closed to both readers and control operations.
func (h *Handler) retireRegistrations() {
	h.eventMu.Lock()
	registrations := h.registrations
	h.registrations = nil
	h.eventMu.Unlock()

	// BeginChange takes the handler's event lock while visiting its ranges.
	for registration := range registrations {
		registration.layout.Forget(registration.tracked)
	}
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
	return faultFileIoctl(h.file, request, data)
}

func readFaultRecord(fd int, record *[eventSize]byte) error {
	n, err := unix.Read(fd, record[:])
	for err == unix.EINTR {
		n, err = unix.Read(fd, record[:])
	}
	if err != nil {
		return err
	}
	if n == 0 {
		return io.EOF
	}
	if n != len(record) {
		return unix.EPROTO
	}
	return nil
}

func setFaultReadDeadline(file *os.File, deadline time.Time) error {
	if file == nil {
		return os.ErrInvalid
	}

	if err := file.SetReadDeadline(deadline); err != nil {
		return &os.PathError{Op: "deadline", Path: "userfaultfd", Err: pollError(err)}
	}
	return nil
}

func adoptFaultFile(fd uintptr) (*os.File, error) {
	file := os.NewFile(fd, "userfaultfd")
	if err := file.SetReadDeadline(time.Time{}); err != nil {
		_ = file.Close()
		return nil, err
	}
	return file, nil
}

func faultFileIoctl(file *os.File, request uintptr, data unsafe.Pointer) error {
	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}

	var callErr error
	if err := conn.Control(func(fd uintptr) {
		callErr = ioctl(fd, request, data)
	}); err != nil {
		return os.ErrClosed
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
