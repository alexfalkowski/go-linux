//go:build linux

package epoll

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"sync"
	"time"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v2/internal/epollfd"
	"golang.org/x/sys/unix"
)

type descriptorRegistrar = epollfd.Registrar[Events, Registration]

// New creates an empty epoll instance and a private eventfd for Close wakeups.
// Both descriptors are atomically close-on-exec. On failure it returns nil and
// closes every acquired descriptor. The caller must close a successful result.
// Syscall errors preserve errno identity through errors.Is and errors.As.
func New() (*Poller, error) {
	fd, err := unix.EpollCreate1(unix.EPOLL_CLOEXEC)
	if err != nil {
		return nil, &os.PathError{Op: "epoll_create1", Path: "epoll", Err: err}
	}

	file := os.NewFile(uintptr(fd), "epoll")

	wakeFD, err := unix.Eventfd(0, unix.EFD_CLOEXEC|unix.EFD_NONBLOCK)
	if err != nil {
		file.Close()
		return nil, &os.PathError{Op: "eventfd2", Path: "epoll", Err: err}
	}

	wake := os.NewFile(uintptr(wakeFD), "epoll-wake")
	// An unread level-triggered wake record remains visible to every waiter.
	err = unix.EpollCtl(fd, unix.EPOLL_CTL_ADD, wakeFD, &unix.EpollEvent{Events: unix.EPOLLIN})
	if err != nil {
		file.Close()
		wake.Close()
		return nil, &os.PathError{Op: "epoll_ctl", Path: "epoll", Err: err}
	}

	p := &Poller{file: file, wake: wake, registrations: make(map[uint64]*Registration)}
	p.descriptorRegistrar = p.addDescriptor
	return p, nil
}

// Poller owns an explicit readiness set and its registrations. Its methods and
// Registration methods are safe for concurrent use; sequences are not atomic.
// Concurrent Wait calls compete for events. Do not copy either owner after
// first use. Zero owners match os.ErrInvalid; nil receivers are unsupported.
// Operations after Close match os.ErrClosed, except argument validation takes
// precedence as documented by Add, Modify, and Wait.
type Poller struct {
	descriptorRegistrar
	file          *os.File
	wake          *os.File
	registrations map[uint64]*Registration
	nextID        uint64
	waits         sync.WaitGroup
	mu            sync.Mutex
	closed        bool
}

// Add registers file with the complete interest mask. Zero interests request
// only the automatically reported Error and Hangup conditions. Nil file or
// unknown bits match os.ErrInvalid before checking the poller's state.
// Unsupported sources, such as ordinary disk files, retain Linux's EPERM.
//
// Add borrows file during this call and duplicates it under lifetime protection
// with F_DUPFD_CLOEXEC. It never consumes file or changes its flags or deadlines,
// even on failure. The registration owns the duplicate until it or the poller
// closes. Closing file does not remove the registration and may no longer signal
// EOF to its peer until the registration closes. Repeated additions of the same
// file create independent registrations. Each successful result must be closed
// or left to Poller.Close. Errors return nil and release any acquired duplicate.
func (p *Poller) Add(file *os.File, interests Events) (*Registration, error) {
	if file == nil {
		return nil, os.ErrInvalid
	}

	return p.add(file, -1, interests)
}

// Wait writes up to len(events) readiness results into events and returns their
// count. Only events[:n] is changed on success; errors return zero. Empty buffers
// or buffers larger than Linux's epoll_event array limit match os.ErrInvalid
// before checking state. Each caller must supply its own result buffer.
//
// A negative timeout waits indefinitely; zero polls immediately; positive values
// bound the wait using Go's monotonic clock. Expiry returns (0, nil). Kernel waits
// round positive durations up to milliseconds and may overrun due to scheduling.
// Long durations use bounded epoll waits without integer truncation. EINTR is
// retried against the original timeout. Source I/O deadlines do not affect Wait.
//
// Close interrupts every pending Wait with os.ErrClosed. Removal racing a wait
// filters events not yet translated to results; an already returned event can
// still name a removed registration. Modify can overlap an older event. No
// goroutines or signal masks are installed; a blocked call can occupy an OS
// thread. This uses baseline epoll waiting, with no newer-wait fallback.
func (p *Poller) Wait(events []Event, timeout time.Duration) (int, error) {
	maxEvents := math.MaxInt32 / int(unsafe.Sizeof(unix.EpollEvent{}))
	if len(events) == 0 || len(events) > maxEvents {
		return 0, os.ErrInvalid
	}

	p.mu.Lock()
	if err := p.stateError(); err != nil {
		p.mu.Unlock()
		return 0, err
	} else {
		p.waits.Add(1)
	}
	p.mu.Unlock()
	defer p.waits.Done()

	return p.waitReady(events, timeout)
}

// Close interrupts all waits, waits for them to leave the kernel, and releases
// the epoll instance, wake file, and all registration duplicates. It leaves
// caller-owned source files open. Repeated Close matches os.ErrClosed. A result
// already translated before Close can still succeed. Close errors do not permit
// retrying descriptor closure; all owned resources are attempted once.
func (p *Poller) Close() error {
	p.mu.Lock()
	if err := p.stateError(); err != nil {
		p.mu.Unlock()
		return err
	}

	p.closed = true
	p.mu.Unlock()

	var record [8]byte
	binary.NativeEndian.PutUint64(record[:], 1)
	_, wakeErr := p.wake.Write(record[:])
	p.waits.Wait()

	err := errors.Join(wakeErr, p.file.Close(), p.wake.Close())
	for _, registration := range p.registrations {
		err = errors.Join(err, registration.closeDescriptor())
	}
	// No operation accesses the map after observing the closed state.
	p.registrations = nil
	return err
}

func (p *Poller) addDescriptor(fd int, interests Events) (*Registration, error) {
	return p.add(nil, fd, interests)
}

// add borrows either a standard file or a descriptor pinned by its source.
func (p *Poller) add(file *os.File, pinnedFD int, interests Events) (*Registration, error) {
	if !validInterests(interests) {
		return nil, os.ErrInvalid
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if err := p.stateError(); err != nil {
		return nil, err
	}
	if p.nextID == math.MaxUint64 {
		return nil, os.NewSyscallError("epoll_ctl", unix.EOVERFLOW)
	}

	fd, err := duplicateSource(file, pinnedFD)
	if err != nil {
		return nil, err
	}

	p.nextID++
	registration := &Registration{poller: p, fd: fd, id: p.nextID}
	if err := p.control(unix.EPOLL_CTL_ADD, registration, interests); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}

	registration.ownDescriptor()
	p.registrations[registration.id] = registration
	return registration, nil
}

// waitReady retains Wait's admission reference across timeout/EINTR retries
// and batches discarded after concurrent registration removal.
func (p *Poller) waitReady(events []Event, timeout time.Duration) (int, error) {
	// Elapsed time retains monotonic measurement even for MaxInt64 durations;
	// adding those durations to time.Now can overflow its monotonic component.
	started := time.Now()
	ready := make([]unix.EpollEvent, len(events))

	for {
		n, err := p.wait(ready, waitMilliseconds(timeout, started))
		count, translateErr := p.translate(events, ready[:n])
		if translateErr != nil {
			return 0, translateErr
		}
		if err != nil && !errors.Is(err, unix.EINTR) {
			return 0, err
		}
		if count > 0 {
			return count, nil
		}

		deadlineReached := timeout > 0 && time.Since(started) >= timeout
		if timeout == 0 || deadlineReached {
			return 0, nil
		}
	}
}

// translate serializes event identity lookup with removal and Close. A batch
// already translated can outlive removal, but can never identify a replacement.
func (p *Poller) translate(events []Event, ready []unix.EpollEvent) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return 0, os.ErrClosed
	}

	var count int
	for _, event := range ready {
		// Fd and Pad hold the two opaque data halves, never descriptor numbers.
		id := uint64(uint32(event.Fd)) | uint64(uint32(event.Pad))<<32 //nolint:gosec // Preserve all opaque token bits.
		if registration := p.registrations[id]; registration != nil {
			events[count] = Event{Registration: registration, Events: Events(event.Events)}
			count++
		}
	}
	return count, nil
}

// stateError requires p.mu. Closed state prevents further control operations
// and wait admissions before Close releases resources.
func (p *Poller) stateError() error {
	if p.file == nil {
		return os.ErrInvalid
	}
	if p.closed {
		return os.ErrClosed
	}
	return nil
}

// control requires p.mu, which excludes registration closure and Poller.Close.
func (p *Poller) control(operation int, registration *Registration, interests Events) error {
	event := unix.EpollEvent{
		Events: uint32(interests),
		//nolint:gosec // Split the opaque token into x/sys's two data fields.
		Fd: int32(registration.id),
		//nolint:gosec // The upper half is also an opaque bit pattern.
		Pad: int32(registration.id >> 32),
	}

	conn, err := p.file.SyscallConn()
	if err != nil {
		return err
	}

	var controlErr error
	err = conn.Control(func(fd uintptr) {
		controlErr = unix.EpollCtl(int(fd), operation, registration.fd, &event)
	})
	if err != nil {
		return err
	}
	if controlErr != nil {
		return &os.PathError{Op: "epoll_ctl", Path: "epoll", Err: controlErr}
	}
	return nil
}

func (p *Poller) wait(events []unix.EpollEvent, milliseconds int) (int, error) {
	conn, err := p.file.SyscallConn()
	if err != nil {
		return 0, err
	}

	var (
		count   int
		waitErr error
	)
	err = conn.Control(func(fd uintptr) {
		count, waitErr = unix.EpollWait(int(fd), events, milliseconds)
	})
	if err != nil {
		return 0, err
	}
	if waitErr != nil {
		return 0, &os.PathError{Op: "epoll_wait", Path: "epoll", Err: waitErr}
	}
	return count, nil
}

func duplicateSource(file *os.File, pinnedFD int) (int, error) {
	if file == nil {
		return duplicateDescriptor(uintptr(pinnedFD))
	}

	conn, err := file.SyscallConn()
	if err != nil {
		return -1, err
	}

	var (
		fd           int
		duplicateErr error
	)
	err = conn.Control(func(source uintptr) {
		fd, duplicateErr = duplicateDescriptor(source)
	})
	if err != nil {
		// RawConn.Control returns Go's private closing error without the
		// normalization provided by ordinary os.File operations.
		return -1, &os.PathError{Op: "fcntl", Path: file.Name(), Err: os.ErrClosed}
	}
	return fd, duplicateErr
}

func duplicateDescriptor(fd uintptr) (int, error) {
	duplicate, err := unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return -1, os.NewSyscallError("fcntl", err)
	}
	return duplicate, nil
}

func waitMilliseconds(timeout time.Duration, started time.Time) int {
	if timeout < 0 {
		return -1
	}
	if timeout == 0 {
		return 0
	}

	remaining := timeout - time.Since(started)
	if remaining <= 0 {
		return 0
	}

	return int(min((remaining-1)/time.Millisecond+1, math.MaxInt32))
}

func validInterests(interests Events) bool {
	const supported = Readable | Writable | Priority | ReadHangup | Error | Hangup | EdgeTriggered | OneShot
	return interests & ^supported == 0
}
