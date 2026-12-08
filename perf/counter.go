//go:build linux

package perf

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Count holds a raw event value and its kernel identity.
type Count struct {
	// Value is the kernel count in the event's units, without multiplexing correction.
	Value uint64

	// ID identifies the event for its lifetime.
	ID uint64
}

// Reading is a snapshot of one counter and its cumulative scheduling times.
type Reading struct {
	// Count contains the raw value and kernel event ID.
	Count Count

	// TimeEnabled is the accumulated enabled time in nanoseconds.
	TimeEnabled uint64

	// TimeRunning is the accumulated scheduled time in nanoseconds.
	TimeRunning uint64
}

// Open acquires a disabled counter for target. The caller owns the counter
// and must close it. Invalid target coordinates, a missing event, and unknown
// flags fail with os.ErrInvalid. Linux syscall errors retain errno identity.
func Open(target Target, config Config) (*Counter, error) {
	pid, cpu, err := target.coordinates()
	if err != nil {
		return nil, os.NewSyscallError("perf_event_open", err)
	}

	attr, err := config.attributes()
	if err != nil {
		return nil, os.NewSyscallError("perf_event_open", err)
	}

	attr.Bits |= unix.PerfBitDisabled
	fd, err := openEvent(attr, pid, cpu, -1, unix.PERF_ATTR_SIZE_VER0)
	if err != nil {
		return nil, err
	}

	return &Counter{set: counterSet{descriptors: []int{fd}}}, nil
}

// Counter owns one performance event. Its methods are safe for concurrent use.
// Coordinate sequences such as enable, work, and disable with other users.
// Use it through a pointer and do not copy it after first use. The zero value
// reports os.ErrInvalid. After Close, methods report os.ErrClosed.
type Counter struct {
	set counterSet
}

// Enable starts or resumes counting, retaining the accumulated value and times.
func (c *Counter) Enable() error {
	return c.set.control(unix.PERF_EVENT_IOC_ENABLE, 0)
}

// Disable stops counting while retaining the accumulated value and times.
func (c *Counter) Disable() error {
	return c.set.control(unix.PERF_EVENT_IOC_DISABLE, 0)
}

// Reset applies Linux's count reset without clearing the enabled or running
// times. Already accumulated counts from exited inherited tasks can remain.
func (c *Counter) Reset() error {
	return c.set.control(unix.PERF_EVENT_IOC_RESET, 0)
}

// ID returns the event ID assigned by Linux.
func (c *Counter) ID() (uint64, error) {
	set := &c.set
	set.mu.Lock()
	defer set.mu.Unlock()

	if err := set.stateError(); err != nil {
		return 0, err
	}

	return eventID(set.descriptors[0])
}

// Read returns the counter value, event ID, and scheduling times in one
// snapshot. Linux can return an empty record for an unschedulable pinned
// event. Read reports that condition as io.EOF.
func (c *Counter) Read() (Reading, error) {
	var record [4 * wordSize]byte
	if err := c.set.read(record[:]); err != nil {
		return Reading{}, err
	}

	return Reading{
		Count:       Count{Value: readWord(record[:], 0), ID: readWord(record[:], 3)},
		TimeEnabled: readWord(record[:], 1),
		TimeRunning: readWord(record[:], 2),
	}, nil
}

// Close releases the counter's descriptor. An error from the kernel leaves the
// counter closed because Linux may already have released the descriptor number.
func (c *Counter) Close() error {
	return c.set.close()
}

const wordSize = 8 // All words in a perf read-format record are u64.

// counterSet serializes operations with the one-time release of descriptor
// numbers. Its membership and ordering are immutable from construction.
type counterSet struct {
	descriptors []int
	mu          sync.Mutex
	closed      bool
}

// stateError requires the lock.
func (set *counterSet) stateError() error {
	if len(set.descriptors) == 0 {
		return os.ErrInvalid
	}
	if set.closed {
		return os.ErrClosed
	}
	return nil
}

func (set *counterSet) control(request uint, flags int) error {
	set.mu.Lock()
	defer set.mu.Unlock()

	if err := set.stateError(); err != nil {
		return err
	}

	return os.NewSyscallError("perf_event ioctl", unix.IoctlSetInt(set.descriptors[0], request, flags))
}

func (set *counterSet) read(record []byte) error {
	set.mu.Lock()
	defer set.mu.Unlock()

	if err := set.stateError(); err != nil {
		return err
	}

	for {
		n, err := unix.Read(set.descriptors[0], record)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}

			return os.NewSyscallError("perf_event read", err)
		}
		if n == 0 {
			return io.EOF
		}
		if n != len(record) {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
}

func (set *counterSet) close() error {
	set.mu.Lock()
	defer set.mu.Unlock()

	if err := set.stateError(); err != nil {
		return err
	}

	set.closed = true
	return closeEvents(set.descriptors)
}

func readWord(record []byte, index int) uint64 {
	return binary.NativeEndian.Uint64(record[index*wordSize:])
}

func openEvent(attr unix.PerfEventAttr, pid, cpu, leader int, minimumSize uint32) (int, error) {
	size := uint32(unsafe.Sizeof(attr))
	attr.Size = size
	fd, err := unix.PerfEventOpen(&attr, pid, cpu, leader, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		// Linux writes the supported size on E2BIG. Retry only if the size
		// preserves all attributes requested by the caller.
		validSize := attr.Size >= minimumSize && attr.Size < size && attr.Size%wordSize == 0
		if !errors.Is(err, unix.E2BIG) || !validSize {
			return -1, os.NewSyscallError("perf_event_open", err)
		}

		fd, err = unix.PerfEventOpen(&attr, pid, cpu, leader, unix.PERF_FLAG_FD_CLOEXEC)
		if err != nil {
			return -1, os.NewSyscallError("perf_event_open", err)
		}
	}
	return fd, nil
}

func eventID(fd int) (uint64, error) {
	id, err := unix.IoctlGetUint64(fd, unix.PERF_EVENT_IOC_ID)
	if err != nil {
		return 0, os.NewSyscallError("PERF_EVENT_IOC_ID", err)
	}
	return id, nil
}

func closeEvents(descriptors []int) error {
	var result error
	for _, fd := range slices.Backward(descriptors) {
		if err := unix.Close(fd); err != nil {
			result = errors.Join(result, os.NewSyscallError("perf_event close", err))
		}
	}
	return result
}
