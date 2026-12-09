//go:build linux

package cgroup

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// PressureClass selects which stalled tasks count toward a PSI trigger.
type PressureClass string

// PressureSome counts time when at least one task stalls on the resource.
const PressureSome PressureClass = "some"

// PressureFull counts time when all non-idle tasks stall on the resource.
const PressureFull PressureClass = "full"

// WatchPressure arms a pressure stall information (PSI) trigger on this group
// and its descendants. resource accepts CPU, Memory, or IO. class accepts
// PressureSome or PressureFull. stall is the cumulative stall threshold within
// window. Both durations must be positive whole microseconds representable as
// uint32, and stall must be at most window. Invalid arguments match os.ErrInvalid
// before checking group state. Linux checks its window limits and the opener's
// permissions. Missing files, denied writes, and kernel rejections retain errno.
//
// Each successful call opens an independent trigger that survives Group.Close.
// The caller must close the watcher. Failure releases acquired descriptors
// and returns nil.
func (g *Group) WatchPressure(resource Controller, class PressureClass, stall, window time.Duration) (*PressureWatcher, error) {
	if !validPressureTrigger(resource, class, stall, window) {
		return nil, os.ErrInvalid
	}

	name := string(resource) + ".pressure"
	// Polling consumes PSI readiness. Keep this descriptor out of Go's poller.
	fd, err := g.openFileDescriptor(name, unix.O_WRONLY)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	command := fmt.Sprintf("%s %d %d", class, stall.Microseconds(), window.Microseconds())
	n, err := file.WriteString(command)
	if err != nil {
		return nil, errors.Join(err, file.Close())
	} else if n != len(command) {
		return nil, errors.Join(io.ErrShortWrite, file.Close())
	}

	// Only Close writes to this counter, once. Keep it out of Go's poller too.
	wake, err := unix.Eventfd(0, unix.EFD_CLOEXEC)
	if err != nil {
		return nil, errors.Join(os.NewSyscallError("eventfd2", err), file.Close())
	}
	return &PressureWatcher{file: file, wake: os.NewFile(uintptr(wake), "pressure-wake")}, nil
}

// PressureWatcher owns one PSI trigger and implements io.Closer. Do not copy
// it after first use. Close can run concurrently with Wait. Concurrent waits
// compete for notifications. The zero value matches os.ErrInvalid. Nil
// receivers are unsupported.
type PressureWatcher struct {
	file   *os.File
	wake   *os.File
	waits  sync.WaitGroup
	mu     sync.Mutex
	closed atomic.Bool
}

// Wait returns nil when Linux reports a threshold notification. Notifications
// can coalesce and Linux reports at most one per trigger window. Zero timeout
// polls immediately, a positive timeout bounds the wait, and a negative one
// waits indefinitely. Expiry matches os.ErrDeadlineExceeded. Close interrupts
// pending waits with os.ErrClosed. If poll reports that the source is gone or
// no longer active, the error matches EIO. A blocked wait can occupy an OS
// thread.
func (w *PressureWatcher) Wait(timeout time.Duration) error {
	if w.file == nil {
		return os.ErrInvalid
	}
	w.mu.Lock()
	if w.closed.Load() {
		w.mu.Unlock()
		return os.ErrClosed
	} else {
		w.waits.Add(1)
	}
	w.mu.Unlock()
	defer w.waits.Done()

	// Close keeps both private descriptors open until admitted waits leave.
	pressureFD, wakeFD := int32(w.file.Fd()), int32(w.wake.Fd()) //nolint:gosec // Linux descriptors fit the signed-int ABI.
	fds := [2]unix.PollFd{
		{Fd: pressureFD, Events: unix.POLLPRI},
		{Fd: wakeFD, Events: unix.POLLIN},
	}
	err := w.poll(fds[:], timeout)
	// The wake descriptor can become readable before Close stores the flag.
	if w.closed.Load() || fds[1].Revents&unix.POLLIN != 0 {
		return os.ErrClosed
	}
	if err != nil {
		return &os.PathError{Op: "ppoll", Path: w.file.Name(), Err: err}
	}
	observed := fds[0].Revents
	failed := observed&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0
	if observed&unix.POLLPRI != 0 && !failed {
		return nil
	}
	return &os.PathError{Op: "ppoll", Path: w.file.Name(), Err: unix.EIO}
}

// Close releases the trigger and interrupts pending waits. If writing the
// wake signal fails, Close returns that error and the watcher stays open for
// another attempt. After successful shutdown, Close matches os.ErrClosed.
func (w *PressureWatcher) Close() error {
	if w.file == nil {
		return os.ErrInvalid
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed.Load() {
		return os.ErrClosed
	}

	// Leave the wake record unread so every pending wait can observe it.
	var record [8]byte
	binary.NativeEndian.PutUint64(record[:], 1)
	n, err := unix.Write(int(w.wake.Fd()), record[:])
	if err != nil {
		return &os.PathError{Op: "write", Path: w.wake.Name(), Err: err}
	} else if n != len(record) {
		return io.ErrShortWrite
	}
	w.closed.Store(true)
	w.waits.Wait()
	return errors.Join(w.file.Close(), w.wake.Close())
}

func (w *PressureWatcher) poll(fds []unix.PollFd, timeout time.Duration) error {
	started := time.Now()
	for !w.closed.Load() {
		var budget *unix.Timespec
		if timeout >= 0 {
			remaining := max(0, timeout-time.Since(started))
			timespec := unix.NsecToTimespec(int64(remaining))
			budget = &timespec
		}

		n, err := unix.Ppoll(fds, budget, nil)
		if errors.Is(err, unix.EINTR) {
			if timeout >= 0 && time.Since(started) >= timeout {
				return os.ErrDeadlineExceeded
			}
			continue
		} else if err != nil {
			return err
		}
		if n == 0 {
			return os.ErrDeadlineExceeded
		}
		return nil
	}
	return os.ErrClosed
}

func validPressureTrigger(resource Controller, class PressureClass, stall, window time.Duration) bool {
	supportedResource := resource == CPU || resource == Memory || resource == IO
	supportedClass := class == PressureSome || class == PressureFull
	validRange := stall > 0 && stall <= window && window/time.Microsecond <= math.MaxUint32
	wholeMicroseconds := stall%time.Microsecond == 0 && window%time.Microsecond == 0
	return supportedResource && supportedClass && validRange && wholeMicroseconds
}
