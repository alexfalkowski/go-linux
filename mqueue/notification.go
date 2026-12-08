//go:build linux

package mqueue

import (
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// NotificationEvent describes the terminal outcome of one kernel registration.
type NotificationEvent uint8

// MessageArrival reports a transition from empty to nonempty. The message may
// already have been received by the time the observer reads this event.
const MessageArrival NotificationEvent = 1

// NotificationRemoved reports that the registering process removed the
// registration through cancellation or by closing a queue descriptor.
const NotificationRemoved NotificationEvent = 2

// Notify arms one kernel registration and returns its owned observer. Linux
// allows one registrant per queue across processes and returns EBUSY if one
// exists. An already queued message does not trigger notification. A send
// delivered directly to a waiting receiver also leaves the registration armed.
// Call Notify again to rearm after delivery. Rearming before draining a
// nonblocking queue avoids missing a new transition after the drain.
//
// This uses Linux's socket-backed SIGEV_THREAD delivery. The caller waits for
// the result with [Notification.Wait]. Linux owns the registration by process,
// and closing any descriptor for the queue in that process removes it. Unlink
// alone leaves it armed. On error Notify returns nil and releases its socket.
func (q *Queue) Notify() (*Notification, error) {
	if err := q.acquire(); err != nil {
		return nil, err
	}
	defer q.release()

	// Linux addresses this unbound socket directly, through the registration.
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.NETLINK_ROUTE)
	if err != nil {
		return nil, &os.PathError{Op: "socket", Path: q.name, Err: err}
	}

	file := os.NewFile(uintptr(fd), q.name)
	if err := file.SetReadDeadline(time.Time{}); err != nil {
		file.Close()
		return nil, err
	}

	var cookie [notificationCookieSize]byte
	event := nativeNotification{cookie: &cookie, signal: int32(fd), mode: notifyThread} //nolint:gosec // Linux descriptors are signed 32-bit integers.
	if err := q.notify(&event); err != nil {
		file.Close()
		return nil, err
	}

	return &Notification{file: file}, nil
}

// ReserveNotification claims the queue's notification registration for the
// calling process without delivering an event (SIGEV_NONE). It has the same
// EBUSY and one-shot transition rules as [Queue.Notify]. Release a pending
// reservation with [Queue.CancelNotification] or by closing a descriptor for
// the queue in the reserving process.
func (q *Queue) ReserveNotification() error {
	return q.setNotification(&nativeNotification{mode: notifyNone})
}

// CancelNotification removes whichever registration the calling process holds
// for this queue, including a silent reservation. It succeeds if the
// registration is absent or belongs to another process. Coordinate rearming
// with cancellation across handles for the same queue. If delivery wins the
// race, the original observer still reports MessageArrival.
func (q *Queue) CancelNotification() error {
	return q.setNotification(nil)
}

func (q *Queue) setNotification(event *nativeNotification) error {
	if err := q.acquire(); err != nil {
		return err
	}
	defer q.release()
	return q.notify(event)
}

func (q *Queue) notify(event *nativeNotification) error {
	_, _, errno := unix.Syscall(unix.SYS_MQ_NOTIFY, uintptr(q.fd), uintptr(unsafe.Pointer(event)), 0)
	if errno != 0 {
		return &os.PathError{Op: "mq_notify", Path: q.name, Err: errno}
	}
	return nil
}

// Notification observes a single process-owned queue registration. Close the
// observation separately from canceling the registration. Methods are safe for
// concurrent use. Do not copy a Notification after first use. The zero value
// matches os.ErrInvalid. Methods after Close match os.ErrClosed.
type Notification struct {
	file     *os.File
	mu       sync.Mutex
	closed   atomic.Bool
	received bool
}

// Wait reads the outcome. After one outcome is read, further waits return
// io.EOF. Concurrent waits compete for that outcome. A Go read deadline can
// expire with os.ErrDeadlineExceeded and permits a subsequent wait. Closing
// the observer interrupts its waits with os.ErrClosed.
func (n *Notification) Wait() (NotificationEvent, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed.Load() {
		return 0, os.ErrClosed
	}
	if n.received {
		return 0, io.EOF
	}

	var cookie [notificationCookieSize + 1]byte
	count, err := n.file.Read(cookie[:])
	if err != nil {
		return 0, err
	}

	n.received = true
	event := NotificationEvent(cookie[notificationCookieSize-1])
	if count != notificationCookieSize || (event != MessageArrival && event != NotificationRemoved) {
		return 0, &os.PathError{Op: "read", Path: n.file.Name(), Err: unix.EPROTO}
	}
	return event, nil
}

// SetReadDeadline sets a Go I/O deadline for pending and future waits. Zero
// clears it. The deadline affects only observation of the registration.
func (n *Notification) SetReadDeadline(deadline time.Time) error {
	err := n.file.SetReadDeadline(deadline)
	if err == nil || n.file == nil {
		return err
	}

	// Notify establishes polling before returning, leaving close as the only
	// possible deadline error on an initialized observer.
	return &os.PathError{Op: "deadline", Path: n.file.Name(), Err: os.ErrClosed}
}

// Close releases the observer and interrupts its waits. Use
// [Queue.CancelNotification] to remove a pending process-owned registration.
// Repeated Close matches os.ErrClosed.
func (n *Notification) Close() error {
	if n.file == nil {
		return os.ErrInvalid
	}

	n.closed.Store(true)
	return n.file.Close()
}

const (
	notifyNone             = 1
	notifyThread           = 2
	notificationCookieSize = 32
)

// Linux's sigevent is 64 bytes. In SIGEV_THREAD mode the kernel reads the
// cookie through sival_ptr and takes the Netlink descriptor from sigev_signo.
type nativeNotification struct {
	cookie *[notificationCookieSize]byte
	signal int32
	mode   int32
	_      [64 - unsafe.Sizeof(uintptr(0)) - 8]byte
}
