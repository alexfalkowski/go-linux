//go:build linux

package seccomp

import (
	"os"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// NotificationID identifies an intercepted syscall on its originating Listener.
type NotificationID uint64

// Notification is one syscall intercepted by a Notify filter.
type Notification struct {
	// ID identifies the request on the listener that received it.
	ID NotificationID
	// ThreadID is the target's Linux TID as seen in the receiver's PID
	// namespace. Zero means the target is outside that namespace's view.
	ThreadID uint32
	// Flags preserves the kernel's notification flags, including unknown bits.
	Flags uint32
	// Syscall is the native syscall number in the reported Architecture.
	Syscall int32
	// Architecture is the Linux audit architecture of the syscall.
	Architecture Architecture
	// InstructionPointer is the target's instruction pointer at interception.
	InstructionPointer uint64
	// Arguments contains the six raw argument registers. The syscall can
	// interpret narrower values or treat these values as target addresses.
	Arguments [6]uint64
}

// Listen attaches a filter containing Notify and returns its owned listener.
// Options must select CallingThread. Lock the loading goroutine before calling
// and leave it locked until it exits, including on error. Start a workload
// from that goroutine to pass the filter down through clone and exec.
//
// Invalid filters and options match os.ErrInvalid. Listener ABI negotiation
// occurs before setting no-new-privileges or installing the filter. An
// incompatible ABI matches EOPNOTSUPP. Other errors preserve kernel errno.
// SetNoNewPrivileges can leave the bit set on failure. An installed filter is
// irreversible, and the listener is close-on-exec.
func (filter *Filter) Listen(options Options) (*Listener, error) {
	if filter == nil || !filter.notifies {
		return nil, os.NewSyscallError("seccomp listen", os.ErrInvalid)
	}
	if options.Synchronization != CallingThread || !options.validPolicy(LogNonAllow|RestartBeforeReceive) {
		return nil, os.NewSyscallError("seccomp listen", os.ErrInvalid)
	}

	sizes, err := queryNotificationSizes()
	if err != nil {
		return nil, err
	}

	flags := uintptr(options.Flags) | unix.SECCOMP_FILTER_FLAG_NEW_LISTENER
	descriptor, err := filter.attach(flags, options.Privileges)
	if err != nil {
		return nil, err
	}

	// Keep the descriptor directly. Wrapping it with os.NewFile would call
	// fcntl on the filtered thread before a supervisor can receive notifications.
	return &Listener{descriptor: int(descriptor), sizes: sizes, initialized: true}, nil
}

// Listener owns the kernel reference used to receive and answer syscall
// notifications. Use a pointer and do not copy it after use. Nil and zero
// listeners match os.ErrInvalid. Operations on a closed listener match
// os.ErrClosed for otherwise valid inputs.
//
// Methods may run concurrently. Callers coordinate which request each worker
// answers and avoid intercepting syscalls needed by the worker itself.
type Listener struct {
	mu          sync.Mutex
	descriptor  int
	active      int
	sizes       notificationSizes
	initialized bool
	closed      bool
}

// Close releases the local listener reference. When the final kernel reference
// is released, pending and future Notify syscalls on this filter return ENOSYS.
// An in-flight operation retains its reference until it returns. In
// particular, Close does not interrupt an already blocked Receive.
func (listener *Listener) Close() error {
	if listener == nil || !listener.initialized {
		return os.ErrInvalid
	}

	listener.mu.Lock()
	if listener.closed {
		listener.mu.Unlock()
		return os.ErrClosed
	}

	listener.closed = true
	closeNow := listener.active == 0
	listener.mu.Unlock()

	if closeNow {
		if err := unix.Close(listener.descriptor); err != nil {
			return os.NewSyscallError("close seccomp listener", err)
		}
	}
	return nil
}

// Receive waits for one intercepted syscall. It can block an OS thread and
// reports EINTR when the kernel interrupts it. ENOENT can mean the awakened
// target disappeared before delivery or no tasks still use the filter.
// Closing the listener does not wake a blocked Receive. Coordinate shutdown
// with target exit or another event that makes the ioctl return.
func (listener *Listener) Receive() (Notification, error) {
	if listener == nil || !listener.initialized {
		return Notification{}, os.ErrInvalid
	}

	request := (*notificationRequest)(notificationBuffer(listener.sizes.request))
	_, err := listener.ioctl("seccomp notification receive", unix.SECCOMP_IOCTL_NOTIF_RECV, unsafe.Pointer(request))
	if err != nil {
		return Notification{}, err
	}

	return Notification{
		ID: request.id, ThreadID: request.tid, Flags: request.flags,
		Syscall: request.data.number, Architecture: request.data.architecture,
		InstructionPointer: request.data.instructionPointer, Arguments: request.data.arguments,
	}, nil
}

// ValidateID checks that the request has been received and is still awaiting
// a response. A stale or unknown ID matches ENOENT. The target can exit or
// abandon the syscall immediately after a successful check.
func (listener *Listener) ValidateID(id NotificationID) error {
	_, err := listener.ioctl("seccomp notification ID", unix.SECCOMP_IOCTL_NOTIF_ID_VALID, unsafe.Pointer(&id))
	return err
}

// Respond skips the syscall and returns value to the target. The Linux
// reserved errno interval [-4095, -1] matches os.ErrInvalid. Use RespondError
// to return an errno. If the target abandons the syscall, the response can
// fail with ENOENT. A request accepts one response.
func (listener *Listener) Respond(id NotificationID, value int64) error {
	if value < 0 && value >= -maxErrno {
		return os.NewSyscallError("seccomp notification respond", os.ErrInvalid)
	}

	return listener.respond(notificationResponse{id: id, value: value})
}

// RespondError skips the syscall and returns errno to the target. Pass a
// positive Linux errno between 1 and 4095 inclusive. Invalid values match
// os.ErrInvalid without answering the request. Stale IDs can return ENOENT.
func (listener *Listener) RespondError(id NotificationID, errno syscall.Errno) error {
	if errno == 0 || errno > maxErrno {
		return os.NewSyscallError("seccomp notification respond", os.ErrInvalid)
	}

	return listener.respond(notificationResponse{id: id, errno: -int32(errno)})
}

// Continue lets the kernel execute the intercepted syscall. Stale IDs can
// return ENOENT. A target can change memory referenced by pointer arguments
// between inspection and execution, so Continue cannot authorize a path or
// other pointer content safely. Use independent kernel enforcement for policy.
// When both Notify and Trace match the syscall, Notify takes precedence and
// continuing produces no seccomp event for the tracer. Keep Trace-mediated
// syscalls outside overlapping Notify rules or enforce required denials with a
// higher-precedence kernel action.
func (listener *Listener) Continue(id NotificationID) error {
	return listener.respond(notificationResponse{id: id, flags: unix.SECCOMP_USER_NOTIF_FLAG_CONTINUE})
}

func (listener *Listener) respond(response notificationResponse) error {
	if listener == nil || !listener.initialized {
		return os.ErrInvalid
	}

	buffer := (*notificationResponse)(notificationBuffer(listener.sizes.response))
	*buffer = response
	_, err := listener.ioctl("seccomp notification respond", unix.SECCOMP_IOCTL_NOTIF_SEND, unsafe.Pointer(buffer))
	return err
}

func (listener *Listener) ioctl(operation string, request uintptr, argument unsafe.Pointer) (int, error) {
	if listener == nil || !listener.initialized {
		return -1, os.ErrInvalid
	}

	listener.mu.Lock()
	if listener.closed {
		listener.mu.Unlock()
		return -1, os.NewSyscallError(operation, os.ErrClosed)
	}

	listener.active++
	listener.mu.Unlock()
	defer listener.finishIoctl()

	result, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(listener.descriptor), request, uintptr(argument))
	if errno != 0 {
		return -1, os.NewSyscallError(operation, errno)
	}

	return int(result), nil
}

func (listener *Listener) finishIoctl() {
	listener.mu.Lock()
	listener.active--
	closeNow := listener.closed && listener.active == 0
	listener.mu.Unlock()

	if closeNow {
		_ = unix.Close(listener.descriptor)
	}
}

const maxErrno = 4095

// x/sys supplies the ioctl numbers but not these layouts. Keep the native
// wire order from Linux's include/uapi/linux/seccomp.h.
type notificationSizes struct {
	request  uint16
	response uint16
	data     uint16
}

type notificationRequest struct {
	id    NotificationID
	tid   uint32
	flags uint32
	data  notificationData
}

type notificationData struct {
	number             int32
	architecture       Architecture
	instructionPointer uint64
	arguments          [6]uint64
}

type notificationResponse struct {
	id    NotificationID
	value int64
	errno int32
	flags uint32
}

func queryNotificationSizes() (notificationSizes, error) {
	const operation = "seccomp(SECCOMP_GET_NOTIF_SIZES)"
	var sizes notificationSizes
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_GET_NOTIF_SIZES, 0, uintptr(unsafe.Pointer(&sizes)))
	if errno != 0 {
		return notificationSizes{}, os.NewSyscallError(operation, errno)
	}

	shortRequest := uintptr(sizes.request) < unsafe.Sizeof(notificationRequest{})
	shortResponse := uintptr(sizes.response) < unsafe.Sizeof(notificationResponse{})
	shortData := uintptr(sizes.data) < unsafe.Sizeof(notificationData{})
	requestCannotFitData := int(sizes.request) < int(unsafe.Offsetof(notificationRequest{}.data))+int(sizes.data)
	if shortRequest || shortResponse || shortData || requestCannotFitData {
		return notificationSizes{}, os.NewSyscallError(operation, unix.EOPNOTSUPP)
	}
	return sizes, nil
}

// Allocate zeroed, eight-byte-aligned storage for the full negotiated size.
func notificationBuffer(size uint16) unsafe.Pointer {
	words := make([]uint64, (int(size)+7)/8)
	return unsafe.Pointer(&words[0])
}
