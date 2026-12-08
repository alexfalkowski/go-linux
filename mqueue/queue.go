//go:build linux

package mqueue

import (
	"os"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// New exclusively creates name in the calling thread's IPC namespace. The
// caller owns the returned handle and must close it. The name remains until
// [Unlink] or namespace teardown. An existing name returns EEXIST and its
// queue is left intact. Linux applies its namespace limits, per-user quota,
// and the caller's umask. Invalid options match os.ErrInvalid.
// A Linux failure opening a newly created queue can leave the name published
// even though New returns a nil handle.
func New(name string, options CreateOptions) (*Queue, error) {
	flags, err := options.Open.flags()
	if err != nil {
		return nil, &os.PathError{Op: "mq_open", Path: name, Err: err}
	}
	if options.Permissions != options.Permissions.Perm() {
		return nil, &os.PathError{Op: "mq_open", Path: name, Err: os.ErrInvalid}
	}
	limits := options.Limits
	var attributes *nativeAttributes
	if limits != (Limits{}) {
		if limits.MaxMessages <= 0 || limits.MessageSize <= 0 {
			return nil, &os.PathError{Op: "mq_open", Path: name, Err: os.ErrInvalid}
		}
		attributes = &nativeAttributes{maxMessages: limits.MaxMessages, messageSize: limits.MessageSize}
	}
	return open(name, flags|unix.O_CREAT|unix.O_EXCL, uint32(options.Permissions), attributes)
}

// Open acquires an existing named queue in the calling thread's IPC namespace.
// The caller owns the result and must close it. A missing name returns ENOENT.
// Each successful call creates a separate open file description with its own
// blocking mode. Linux checks the requested access against queue permissions.
func Open(name string, options OpenOptions) (*Queue, error) {
	flags, err := options.flags()
	if err != nil {
		return nil, &os.PathError{Op: "mq_open", Path: name, Err: err}
	}
	return open(name, flags, 0, nil)
}

// Unlink removes name in the calling thread's IPC namespace. Open handles
// retain the old queue and its messages until their last reference is gone.
// A new queue can use the name immediately. A missing name returns ENOENT.
func Unlink(name string) error {
	path, err := nativeName(name)
	if err != nil {
		return &os.PathError{Op: "mq_unlink", Path: name, Err: err}
	}
	_, _, errno := unix.Syscall(unix.SYS_MQ_UNLINK, uintptr(unsafe.Pointer(path)), 0, 0)
	if errno != 0 {
		return &os.PathError{Op: "mq_unlink", Path: name, Err: errno}
	}
	return nil
}

// Queue owns a close-on-exec descriptor for a named POSIX message queue.
// Methods are safe for concurrent use. Do not copy a Queue after first use.
// The zero value owns nothing and its methods match os.ErrInvalid. Valid
// operations after Close match os.ErrClosed. SetBlocking validates its mode
// before checking the handle. Kernel errors preserve errno.
type Queue struct {
	name   string
	mu     sync.Mutex
	fd     int
	active int
	closed bool
}

// Close releases this handle without unlinking its queue. Operations already
// admitted can finish and keep the descriptor alive until the last returns.
// Close returns without interrupting or waiting for those operations. Repeated
// calls match os.ErrClosed.
func (q *Queue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.name == "" {
		return os.ErrInvalid
	}
	if q.closed {
		return os.ErrClosed
	}
	q.closed = true
	if q.active == 0 {
		if err := unix.Close(q.fd); err != nil {
			return &os.PathError{Op: "close", Path: q.name, Err: err}
		}
	}
	return nil
}

// Send enqueues one message, including a zero-length message, at priority.
// A payload exceeding the queue's message size returns EMSGSIZE. The kernel
// rejects priorities above 32767 with EINVAL and sends through a read-only
// handle with EBADF. A full queue waits in the kernel or returns EAGAIN in
// nonblocking mode. An interrupted syscall can return EINTR.
func (q *Queue) Send(payload []byte, priority Priority) error {
	if err := q.acquire(); err != nil {
		return err
	}
	defer q.release()
	_, _, errno := unix.Syscall6(unix.SYS_MQ_TIMEDSEND, uintptr(q.fd), uintptr(unsafe.Pointer(unsafe.SliceData(payload))),
		uintptr(len(payload)), uintptr(priority), 0, 0)
	if errno != 0 {
		return &os.PathError{Op: "mq_timedsend", Path: q.name, Err: errno}
	}
	return nil
}

// Receive removes the oldest message of the highest available priority and
// returns its byte count and priority. The buffer must hold the queue's maximum
// message size. A smaller buffer returns EMSGSIZE and leaves the message queued.
// A zero count on success is a zero-length message. An empty queue waits in
// the kernel or returns EAGAIN in nonblocking mode. A write-only handle returns
// EBADF. An interrupted syscall can return EINTR.
func (q *Queue) Receive(buffer []byte) (int, Priority, error) {
	if err := q.acquire(); err != nil {
		return 0, 0, err
	}
	defer q.release()
	var priority Priority
	count, _, errno := unix.Syscall6(unix.SYS_MQ_TIMEDRECEIVE, uintptr(q.fd), uintptr(unsafe.Pointer(unsafe.SliceData(buffer))),
		uintptr(len(buffer)), uintptr(unsafe.Pointer(&priority)), 0, 0)
	if errno != 0 {
		return 0, 0, &os.PathError{Op: "mq_timedreceive", Path: q.name, Err: errno}
	}
	return int(count), priority, nil
}

// Attributes reads the current depth, effective limits, and the handle's
// status flags in one syscall.
func (q *Queue) Attributes() (Attributes, error) {
	return q.attributes(nil)
}

// SetBlocking changes this open file description's waiting behavior and
// returns the previous attributes atomically. Independent Open calls retain
// their own modes. Changing the mode does not wake operations already waiting.
// An unknown mode matches os.ErrInvalid.
func (q *Queue) SetBlocking(mode BlockingMode) (Attributes, error) {
	flags, err := mode.flags()
	if err != nil {
		return Attributes{}, &os.PathError{Op: "mq_getsetattr", Path: q.name, Err: err}
	}
	return q.attributes(&nativeAttributes{flags: flags})
}

func (q *Queue) attributes(change *nativeAttributes) (Attributes, error) {
	if err := q.acquire(); err != nil {
		return Attributes{}, err
	}
	defer q.release()
	var snapshot nativeAttributes
	_, _, errno := unix.Syscall(unix.SYS_MQ_GETSETATTR, uintptr(q.fd), uintptr(unsafe.Pointer(change)), uintptr(unsafe.Pointer(&snapshot)))
	if errno != 0 {
		return Attributes{}, &os.PathError{Op: "mq_getsetattr", Path: q.name, Err: errno}
	}
	return Attributes{
		Limits:       Limits{MaxMessages: snapshot.maxMessages, MessageSize: snapshot.messageSize},
		Messages:     snapshot.messages,
		Nonblocking:  snapshot.flags&unix.O_NONBLOCK != 0,
		UnknownFlags: uint(snapshot.flags &^ unix.O_NONBLOCK),
	}, nil
}

func (q *Queue) acquire() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.name == "" {
		return os.ErrInvalid
	}
	if q.closed {
		return os.ErrClosed
	}
	q.active++
	return nil
}

func (q *Queue) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.active--
	if q.active == 0 && q.closed {
		// Linux's queue flush succeeds for an owned descriptor. Never retry close.
		_ = unix.Close(q.fd)
	}
}

func open(name string, flags int, permissions uint32, attributes *nativeAttributes) (*Queue, error) {
	path, err := nativeName(name)
	if err != nil {
		return nil, &os.PathError{Op: "mq_open", Path: name, Err: err}
	}
	fd, _, errno := unix.Syscall6(unix.SYS_MQ_OPEN, uintptr(unsafe.Pointer(path)), uintptr(flags),
		uintptr(permissions), uintptr(unsafe.Pointer(attributes)), 0, 0)
	if errno != 0 {
		return nil, &os.PathError{Op: "mq_open", Path: name, Err: errno}
	}
	return &Queue{name: name, fd: int(fd)}, nil
}

func nativeName(name string) (*byte, error) {
	component, hasSlash := strings.CutPrefix(name, "/")
	if !hasSlash || component == "" || component == "." || component == ".." || strings.Contains(component, "/") {
		return nil, os.ErrInvalid
	}
	path, err := unix.BytePtrFromString(component)
	if err != nil {
		return nil, os.ErrInvalid
	}
	return path, nil
}

// Linux mq_attr uses eight native long slots, including four reserved slots.
type nativeAttributes struct {
	flags       int
	maxMessages int
	messageSize int
	messages    int
	reserved    [4]int
}
