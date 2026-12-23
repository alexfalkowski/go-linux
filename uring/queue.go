//go:build linux

package uring

import (
	"errors"
	"math"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

var (
	// ErrQueueFull means the requested kind of submission has no free slot.
	// Wait frees the slot when it returns the completion that occupies it.
	ErrQueueFull = errors.New("io_uring queue is full")

	// ErrNoPending means the queue has no outstanding completion to wait for.
	ErrNoPending = errors.New("io_uring queue has no pending requests")
)

// RequestID identifies one request within its queue. A failed single-request submission returns zero.
type RequestID uint64

// Completion contains the outcome of one terminal request.
type Completion struct {
	// Err preserves a failed operation's Linux errno and any file-reference
	// close error. A positive short transfer can have a nil Err.
	Err error
	// ID identifies the request that completed. For I/O, its buffer is available again.
	ID RequestID
	// N is the number of bytes transferred by I/O. Zero can indicate end
	// of file. For poll requests, N holds the event mask (see PollEvents).
	// Allocation, sync, timeout, and cancellation completions have a zero N.
	N int
}

// New opens a queue with room for depth outstanding ordinary requests and one
// cancellation request, including completions the caller has yet to read.
// Depth must be between 1 and 32768.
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
// Operations are safe for concurrent use and serialize. SubmitCancel can
// submit while Wait or Close is blocked for a kernel completion.
type Queue struct {
	pending      map[RequestID]*request
	buffers      []*fixedBuffer
	ring         ring
	nextID       RequestID
	cancelID     RequestID
	depth        int
	files        int
	fixedPending int
	ioMu         sync.Mutex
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
	return q.submitOperation(ReadAt(file, buffer, offset))
}

// SubmitWriteAt starts a positional write on a regular file, at offset even
// when the file has O_APPEND. The buffer lifetime, direct I/O fork restriction,
// file borrowing, and POSIX record-lock effects are the same as for [Queue.SubmitReadAt].
func (q *Queue) SubmitWriteAt(file *os.File, buffer []byte, offset int64) (RequestID, error) {
	return q.submitOperation(WriteAt(file, buffer, offset))
}

// SubmitCancel asks Linux to cancel a request by its queue-local ID.
// It requires a nonzero target and probes the cancellation opcode on first use.
// An accepted cancellation occupies its own slot until its completion is
// consumed. SubmitCancel returns ErrQueueFull while that slot is occupied,
// even if there is room for more I/O.
//
// Wait reports the cancellation and the target separately. A target that has
// already completed can yield ENOENT for the cancellation. Linux can also
// report EALREADY if cancellation could not stop a running operation. Keep
// the target's buffer available to the kernel until the target's completion
// is consumed or Close finishes draining the queue.
func (q *Queue) SubmitCancel(target RequestID) (RequestID, error) {
	q.mu.Lock()
	defer q.mu.Unlock()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	if target == 0 {
		return 0, os.ErrInvalid
	}
	if q.cancelID != 0 {
		return 0, ErrQueueFull
	}
	if q.nextID == math.MaxUint64 {
		return 0, unix.EOVERFLOW
	}
	if !q.ring.cancelProbed {
		if err := q.ring.probeOpcodes(opAsyncCancel); err != nil {
			return 0, err
		}

		q.ring.cancelProbed = true
	}

	id, err := q.submitEntry(submissionEntry{opcode: opAsyncCancel, fd: -1, address: uint64(target)})
	if err != nil {
		return 0, err
	}

	q.cancelID = id
	return id, nil
}

// Wait consumes the next available completion in kernel completion order.
// It blocks while requests are pending and none has completed. A syscall
// error leaves outstanding requests and their buffers owned by the queue.
func (q *Queue) Wait() (Completion, error) {
	q.lockIO()
	defer q.unlockIO()
	return q.wait(completionWait{})
}

// WaitTimeout consumes the next completion, allowing up to timeout for the
// kernel wait after this call acquires the queue's completion lock. A zero
// timeout checks for an available completion.
// A negative timeout returns os.ErrInvalid. Expiry returns ETIME as the wait
// error and leaves requests pending. A timeout request's own expiry instead
// appears in that request's Completion.Err.
func (q *Queue) WaitTimeout(timeout time.Duration) (Completion, error) {
	if timeout < 0 {
		return Completion{}, os.ErrInvalid
	}

	q.lockIO()
	defer q.unlockIO()
	return q.wait(completionWait{started: time.Now(), timeout: timeout})
}

// Close waits for all outstanding requests and discards unread completions.
// A wait error leaves the queue open and any remaining buffers retained so
// Close can be retried. Once drained, the queue rejects further I/O. If an
// unmap fails, retry Close to release the remaining mappings.
func (q *Queue) Close() error {
	q.lockIO()
	defer q.unlockIO()

	if q.ring.entries == nil && q.ring.shared == nil {
		return q.checkOpen()
	}

	var cleanupErr error
	for q.hasPending() {
		_, releaseErr, err := q.reap(completionWait{})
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

func (q *Queue) wait(wait completionWait) (Completion, error) {
	if err := q.checkOpen(); err != nil {
		return Completion{}, err
	}
	if !q.hasPending() {
		return Completion{}, ErrNoPending
	}

	entry, cleanupErr, err := q.reap(wait)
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

func (q *Queue) prepareIO(file *os.File, buffer []byte, offset int64, maxBytes int, operation uint8, flags uint32) (submission, error) {
	size := len(buffer)
	if file == nil || size <= 0 || size > maxBytes || offset < 0 {
		return submission{}, os.ErrInvalid
	}

	if err := q.checkCapacity(1); err != nil {
		return submission{}, err
	}

	fd, err := duplicateRegularFile(file)
	if err != nil {
		return submission{}, err
	}

	req := &request{fd: fd}
	req.pin.Pin(&buffer[0])
	activePins.Store(req, struct{}{})
	length := uint32(size) //nolint:gosec // maxBytes is at most math.MaxInt32 for every submission.
	entry := submissionEntry{
		opcode: operation, flags: sqeAsync, offset: uint64(offset),
		address: uint64(uintptr(unsafe.Pointer(&buffer[0]))), length: length,
		opFlags: flags,
	}
	return fileSubmission(entry, req), nil
}

func (q *Queue) checkCapacity(count int) error {
	if count > q.depth-len(q.pending) {
		return ErrQueueFull
	}
	if uint64(count) > math.MaxUint64-uint64(q.nextID) { //nolint:gosec // Callers submit a positive number of entries.
		return unix.EOVERFLOW
	}
	return nil
}

func (q *Queue) submitOperation(operation Operation) (RequestID, error) {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}

	staged, err := operation.prepare(q, math.MaxInt32)
	if err != nil {
		return 0, err
	}

	return q.submitStaged(staged)
}

func (q *Queue) submitStaged(staged submission) (RequestID, error) {
	id, err := q.submitEntry(staged.entry)
	if err != nil {
		if staged.request != nil {
			err = errors.Join(err, staged.request.release())
		}
		return 0, err
	}

	q.track(id, staged.request)
	return id, nil
}

func (q *Queue) track(id RequestID, req *request) {
	q.pending[id] = req
	if req.usesFixedTables() {
		q.fixedPending++
	}
}

func (q *Queue) submitEntry(entry submissionEntry) (RequestID, error) {
	id := q.nextID + 1
	entry.userData = uint64(id)
	if _, err := q.ring.submit([]submissionEntry{entry}); err != nil {
		return 0, err
	}

	q.nextID = id
	return id, nil
}

// Only cancellation bypasses ioMu. Holding it protects the ring and preserves
// I/O and table serialization when reap releases mu for a kernel wait.
func (q *Queue) lockIO() {
	q.ioMu.Lock()
	q.mu.Lock()
}

func (q *Queue) unlockIO() {
	q.mu.Unlock()
	q.ioMu.Unlock()
}

func (q *Queue) hasPending() bool {
	return len(q.pending) != 0 || q.cancelID != 0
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

func (q *Queue) reap(wait completionWait) (completionEntry, error, error) {
	q.mu.Unlock()
	entry, err := q.ring.nextCompletion(wait)
	q.mu.Lock()
	if err != nil {
		return completionEntry{}, nil, err
	}

	id := RequestID(entry.userData)
	if id == q.cancelID && id != 0 {
		q.cancelID = 0
		return entry, nil, nil
	}

	req, found := q.pending[id]
	if !found {
		return completionEntry{}, nil, os.NewSyscallError("io_uring completion ID", unix.EIO)
	}

	delete(q.pending, id)
	if req.usesFixedTables() {
		q.fixedPending--
	}

	return entry, req.release(), nil
}

// The kernel only sees numeric addresses. Root request and registration
// pinners independently of the queue so they survive an abandoned queue.
var activePins sync.Map

type request struct {
	pin   runtime.Pinner
	fd    int
	fixed bool
}

func (r *request) usesFixedTables() bool {
	// Scalar fixed I/O needs only the table's pins and kernel references.
	return r == nil || r.fixed
}

func (r *request) release() error {
	if r == nil {
		return nil
	}

	r.pin.Unpin()
	activePins.Delete(r)
	if r.fd < 0 {
		return nil
	}

	return os.NewSyscallError("close io_uring file reference", unix.Close(r.fd))
}

func fileSubmission(entry submissionEntry, req *request) submission {
	entry.fd = int32(req.fd) //nolint:gosec // Linux returns descriptors as nonnegative signed 32-bit integers.
	return submission{entry: entry, request: req}
}

func duplicateRegularFile(file *os.File) (int, error) {
	fd, err := duplicateFile(file)
	if err != nil {
		return -1, err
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

func duplicateFile(file *os.File) (int, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return -1, err
	}

	var (
		fd           int
		duplicateErr error
	)
	err = raw.Control(func(source uintptr) {
		fd, duplicateErr = unix.FcntlInt(source, unix.F_DUPFD_CLOEXEC, 0)
	})
	if err != nil {
		return -1, os.ErrClosed
	}
	if duplicateErr != nil {
		return -1, os.NewSyscallError("fcntl F_DUPFD_CLOEXEC", duplicateErr)
	}

	return fd, nil
}
