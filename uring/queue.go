//go:build linux

package uring

import (
	"errors"
	"math"
	"os"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ErrQueueFull means all request slots are occupied. Wait frees a slot.
var ErrQueueFull = errors.New("io_uring queue is full")

// ErrNoPending means the queue has no outstanding completion to wait for.
var ErrNoPending = errors.New("io_uring queue has no pending requests")

// RequestID identifies one request within its queue. A failed submission returns zero.
type RequestID uint64

// Completion contains the outcome of one terminal file operation.
type Completion struct {
	// Err preserves a failed operation's Linux errno and any file-reference
	// close error. A positive short transfer can have a nil Err.
	Err error
	// ID identifies the request whose buffer is available again.
	ID RequestID
	// N is the number of bytes transferred. Zero can indicate end of file.
	N int
}

// New opens a queue with room for depth outstanding requests, including
// completions the caller has yet to read. Depth must be between 1 and 32768.
func New(depth int) (*Queue, error) {
	if depth <= 0 || depth > maxDepth {
		return nil, os.ErrInvalid
	}

	ring, err := openRing(uint32(depth))
	if err != nil {
		return nil, err
	}

	return &Queue{ring: ring, depth: depth, pending: make(map[RequestID]*request)}, nil
}

// Queue owns an io_uring descriptor and its mappings. Use it through a
// pointer and close it explicitly. Its zero value returns os.ErrInvalid.
// Operations are safe for concurrent use and serialize, including while
// Wait or Close blocks for a kernel completion.
type Queue struct {
	pending      map[RequestID]*request
	buffers      []*fixedBuffer
	ring         ring
	nextID       RequestID
	depth        int
	files        int
	fixedPending int
	mu           sync.Mutex
}

// SubmitReadAt starts a positional read on a regular file. The queue borrows
// file and retains an independent reference on success. The caller must leave
// the nonempty buffer and its backing storage untouched until Wait returns
// its completion or Close drains the queue. Direct I/O using a Go heap buffer
// or other private memory must complete before the process forks.
//
// The queue closes its duplicate descriptor when Wait or Close consumes the
// completion, or when submission fails after duplication. Closing it releases
// all POSIX record locks the process holds on the inode, even if file stays open.
func (q *Queue) SubmitReadAt(file *os.File, buffer []byte, offset int64) (RequestID, error) {
	return q.submit(file, buffer, offset, opRead, 0)
}

// SubmitWriteAt starts a positional write on a regular file, at offset even
// when the file has O_APPEND. The buffer lifetime, direct I/O fork restriction,
// file borrowing, and POSIX record-lock effects are the same as for [Queue.SubmitReadAt].
func (q *Queue) SubmitWriteAt(file *os.File, buffer []byte, offset int64) (RequestID, error) {
	return q.submit(file, buffer, offset, opWrite, unix.RWF_NOAPPEND)
}

// Wait consumes the next available completion in kernel completion order.
// It blocks while requests are pending and none has completed. A syscall
// error leaves outstanding requests and their buffers owned by the queue.
func (q *Queue) Wait() (Completion, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if err := q.checkOpen(); err != nil {
		return Completion{}, err
	}
	if len(q.pending) == 0 {
		return Completion{}, ErrNoPending
	}

	entry, cleanupErr, err := q.reap()
	if err != nil {
		return Completion{}, err
	}

	completion := Completion{ID: RequestID(entry.userData), Err: cleanupErr}
	if entry.result < 0 {
		completion.Err = errors.Join(unix.Errno(-entry.result), cleanupErr)
	} else {
		completion.N = int(entry.result)
	}
	return completion, nil
}

// Close waits for all outstanding requests and discards unread completions.
// A wait error leaves the queue open and any remaining buffers retained so
// Close can be retried. Once drained, the queue rejects further I/O. If an
// unmap fails, retry Close to release the remaining mappings.
func (q *Queue) Close() error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if q.ring.entries == nil && q.ring.shared == nil {
		return q.checkOpen()
	}

	var cleanupErr error
	for len(q.pending) != 0 {
		_, releaseErr, err := q.reap()
		if err != nil {
			return errors.Join(cleanupErr, err)
		}
		cleanupErr = errors.Join(cleanupErr, releaseErr)
	}

	closeErr := q.ring.close()
	releaseFixedBuffers(q.buffers)
	q.buffers = nil
	q.files = 0
	return errors.Join(cleanupErr, closeErr)
}

func (q *Queue) submit(file *os.File, buffer []byte, offset int64, operation uint8, flags uint32) (RequestID, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	size := len(buffer)
	if file == nil || size <= 0 || size > math.MaxInt32 || offset < 0 {
		return 0, os.ErrInvalid
	}
	if err := q.checkCapacity(); err != nil {
		return 0, err
	}

	fd, err := duplicateRegularFile(file)
	if err != nil {
		return 0, err
	}

	req := &request{fd: fd}
	req.pin.Pin(&buffer[0])
	activePins.Store(req, struct{}{})
	kernelFD := int32(fd) //nolint:gosec // Linux returns descriptors as nonnegative signed 32-bit integers.
	entry := submissionEntry{
		opcode: operation, flags: sqeAsync, fd: kernelFD, offset: uint64(offset),
		address: uint64(uintptr(unsafe.Pointer(&buffer[0]))), length: uint32(size),
		rwFlags: flags,
	}
	id, err := q.enqueue(entry, req)
	if err != nil {
		return 0, errors.Join(err, req.release())
	}
	return id, nil
}

func (q *Queue) checkCapacity() error {
	if len(q.pending) == q.depth {
		return ErrQueueFull
	}
	if q.nextID == math.MaxUint64 {
		return unix.EOVERFLOW
	}
	return nil
}

func (q *Queue) enqueue(entry submissionEntry, req *request) (RequestID, error) {
	id := q.nextID + 1
	entry.userData = uint64(id)
	if err := q.ring.submit(entry); err != nil {
		return 0, err
	}

	q.nextID = id
	q.pending[id] = req
	return id, nil
}

func (q *Queue) checkOpen() error {
	if q.depth == 0 {
		return os.ErrInvalid
	}
	if q.ring.fd < 0 {
		return os.ErrClosed
	}
	return nil
}

func (q *Queue) reap() (completionEntry, error, error) {
	entry, err := q.ring.nextCompletion()
	if err != nil {
		return completionEntry{}, nil, err
	}

	id := RequestID(entry.userData)
	req, found := q.pending[id]
	if !found {
		return completionEntry{}, nil, os.NewSyscallError("io_uring completion ID", unix.EIO)
	}
	delete(q.pending, id)
	// Fixed requests use the table's resources in place of per-request pins.
	if req == nil {
		q.fixedPending--
		return entry, nil, nil
	}
	return entry, req.release(), nil
}

// The kernel only sees numeric addresses. Root request and registration
// pinners independently of the queue so they survive an abandoned queue.
var activePins sync.Map

type request struct {
	pin runtime.Pinner
	fd  int
}

func (r *request) release() error {
	r.pin.Unpin()
	activePins.Delete(r)
	return os.NewSyscallError("close io_uring file reference", unix.Close(r.fd))
}

func duplicateRegularFile(file *os.File) (int, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return -1, err
	}

	var fd int
	var duplicateErr error
	err = raw.Control(func(source uintptr) {
		fd, duplicateErr = unix.FcntlInt(source, unix.F_DUPFD_CLOEXEC, 0)
	})
	if err != nil {
		return -1, os.ErrClosed
	}
	if duplicateErr != nil {
		return -1, os.NewSyscallError("fcntl F_DUPFD_CLOEXEC", duplicateErr)
	}

	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return -1, errors.Join(os.NewSyscallError("fstat", err), unix.Close(fd))
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return -1, errors.Join(os.ErrInvalid, unix.Close(fd))
	}

	return fd, nil
}
