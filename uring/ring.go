//go:build linux

package uring

import (
	"errors"
	"math"
	"os"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux 7.0 include/uapi/linux/io_uring.h. x/sys supplies the syscall
// numbers but does not declare the queue layouts or their constants.
const (
	setupSubmitAll  = 1 << 7
	setupNoSQArray  = 1 << 16
	featSingleMmap  = 1 << 0
	featRegbufTypes = 1 << 18 // Linux 7.4 IORING_FEAT_REGBUF_TYPES

	enterGetEvents = 1 << 0
	enterExtArg    = 1 << 3

	sqeFixedFile = 1 << 0
	sqeLink      = 1 << 2
	sqeAsync     = 1 << 4

	opReadv       = 1
	opWritev      = 2
	opFsync       = 3
	opReadFixed   = 4
	opWriteFixed  = 5
	opPollAdd     = 6
	opTimeout     = 11
	opAsyncCancel = 14
	opLinkTimeout = 15
	opFallocate   = 17
	opRead        = 22
	opWrite       = 23
	opReadvFixed  = 60
	opWritevFixed = 61

	offSQRing = 0
	offSQEs   = 0x10000000
)

const maxDepth = 32768

func maxReadWriteCount() int {
	return math.MaxInt32 &^ (os.Getpagesize() - 1)
}

type submissionOffsets struct {
	head, tail uint32
	_          [6]uint32
	_          uint64
}

type completionOffsets struct {
	head, tail uint32
	_          [3]uint32
	entries    uint32
	_          [2]uint32
	_          uint64
}

type ringParams struct {
	sqEntries, cqEntries, flags uint32
	_                           [2]uint32
	features                    uint32
	_                           [4]uint32
	sq                          submissionOffsets
	cq                          completionOffsets
}

type submissionEntry struct {
	opcode   uint8
	flags    uint8
	priority uint16
	fd       int32
	offset   uint64
	address  uint64
	length   uint32
	opFlags  uint32
	userData uint64
	bufIndex uint16
	reserved [22]byte
}

type completionEntry struct {
	userData uint64
	result   int32
	flags    uint32
}

type getEventsArg struct {
	_        [2]uint64
	timespec uint64
}

var (
	_ [120]byte = [unsafe.Sizeof(ringParams{})]byte{}
	_ [64]byte  = [unsafe.Sizeof(submissionEntry{})]byte{}
	_ [16]byte  = [unsafe.Sizeof(completionEntry{})]byte{}
	_ [24]byte  = [unsafe.Sizeof(getEventsArg{})]byte{}
)

type completionWait struct {
	started time.Time
	timeout time.Duration
}

func (w completionWait) remaining() time.Duration {
	return max(w.timeout-time.Since(w.started), 0)
}

func openRing(depth uint32) (ring, error) {
	params := ringParams{flags: setupNoSQArray | setupSubmitAll}
	fd, _, errno := unix.Syscall(unix.SYS_IO_URING_SETUP, uintptr(depth), uintptr(unsafe.Pointer(&params)), 0)
	if errno != 0 {
		return ring{}, os.NewSyscallError("io_uring_setup", errno)
	}

	r, err := mapRing(int(fd), params)
	if err != nil {
		return ring{}, errors.Join(err, unix.Close(int(fd)))
	}

	return r, nil
}

func mapRing(fd int, params ringParams) (ring, error) {
	if params.features&featSingleMmap == 0 {
		return ring{}, os.NewSyscallError("io_uring_setup", unix.EOPNOTSUPP)
	}

	// With NO_SQARRAY the one shared mapping ends with the CQ entries.
	// SQEs live in their own mapping. Entry counts are powers of two.
	// Linux defaults to twice as many CQ entries as SQ entries, enough
	// for one completion per I/O slot and the separate cancellation slot.
	cqeOffset := params.cq.entries
	cqBytes := int(cqeOffset) + int(params.cqEntries)*int(unsafe.Sizeof(completionEntry{}))
	sqeBytes := int(params.sqEntries) * int(unsafe.Sizeof(submissionEntry{}))
	protection := unix.PROT_READ | unix.PROT_WRITE

	shared, err := unix.Mmap(fd, offSQRing, cqBytes, protection, unix.MAP_SHARED)
	if err != nil {
		return ring{}, os.NewSyscallError("mmap io_uring rings", err)
	}

	entries, err := unix.Mmap(fd, offSQEs, sqeBytes, protection, unix.MAP_SHARED)
	if err != nil {
		return ring{}, errors.Join(os.NewSyscallError("mmap io_uring SQEs", err), unix.Munmap(shared))
	}

	return ring{
		fd: fd, shared: shared, entries: entries,
		sqHead:   (*uint32)(unsafe.Pointer(&shared[params.sq.head])),
		sqTail:   (*uint32)(unsafe.Pointer(&shared[params.sq.tail])),
		cqHead:   (*uint32)(unsafe.Pointer(&shared[params.cq.head])),
		cqTail:   (*uint32)(unsafe.Pointer(&shared[params.cq.tail])),
		sqes:     unsafe.Slice((*submissionEntry)(unsafe.Pointer(&entries[0])), params.sqEntries),
		cqes:     unsafe.Slice((*completionEntry)(unsafe.Pointer(&shared[cqeOffset])), params.cqEntries),
		features: params.features,
		sqMask:   params.sqEntries - 1,
		cqMask:   params.cqEntries - 1,
	}, nil
}

type ring struct {
	shared, entries   []byte
	sqHead, sqTail    *uint32
	cqHead, cqTail    *uint32
	sqes              []submissionEntry
	cqes              []completionEntry
	fd                int
	sqMask, cqMask    uint32
	features          uint32
	fixedIOProbed     bool
	fixedVectorProbed bool
	cancelProbed      bool
}

func (r *ring) submit(entries []submissionEntry) (int, error) {
	tail := atomic.LoadUint32(r.sqTail)
	for index, entry := range entries {
		position := tail + uint32(index)
		r.sqes[position&r.sqMask] = entry
	}
	count := uint32(len(entries)) //nolint:gosec // A submission fits in the bounded SQ.
	atomic.StoreUint32(r.sqTail, tail+count)

	_, _, errno := unix.Syscall6(unix.SYS_IO_URING_ENTER, uintptr(r.fd), uintptr(count), 0, 0, 0, 0)
	head := atomic.LoadUint32(r.sqHead)
	consumed := int(head - tail)
	if head == tail+count {
		return consumed, nil
	}

	// With SQ polling disabled, no kernel thread consumes the suffix after
	// enter returns. Linux has already finalized any links in the prefix.
	atomic.StoreUint32(r.sqTail, head)
	if errno != 0 {
		return consumed, os.NewSyscallError("io_uring_enter submit", errno)
	}

	return consumed, os.NewSyscallError("io_uring_enter submit", unix.EIO)
}

func (r *ring) nextCompletion(wait completionWait) (completionEntry, error) {
	head := atomic.LoadUint32(r.cqHead)
	for atomic.LoadUint32(r.cqTail) == head {
		errno := r.enterWait(wait)
		if errno != 0 && errno != unix.EINTR {
			return completionEntry{}, os.NewSyscallError("io_uring_enter wait", errno)
		}
		if !wait.started.IsZero() && wait.remaining() == 0 && atomic.LoadUint32(r.cqTail) == head {
			return completionEntry{}, os.NewSyscallError("io_uring_enter wait", unix.ETIME)
		}
	}

	// Load the CQ tail before reading the CQE and copy it before returning
	// the slot to the kernel.
	entry := r.cqes[head&r.cqMask]
	atomic.StoreUint32(r.cqHead, head+1)
	return entry, nil
}

func (r *ring) enterWait(wait completionWait) unix.Errno {
	if wait.started.IsZero() {
		_, _, errno := unix.Syscall6(unix.SYS_IO_URING_ENTER, uintptr(r.fd), 0, 1, enterGetEvents, 0, 0)
		return errno
	}

	ts := timeoutTimespec(wait.remaining())
	var pin runtime.Pinner
	pin.Pin(&ts)
	defer pin.Unpin()
	arg := getEventsArg{timespec: uint64(uintptr(unsafe.Pointer(&ts)))}
	_, _, errno := unix.Syscall6(unix.SYS_IO_URING_ENTER, uintptr(r.fd), 0, 1,
		enterGetEvents|enterExtArg, uintptr(unsafe.Pointer(&arg)), unsafe.Sizeof(arg))
	return errno
}

func (r *ring) close() error {
	var closeErr error
	if r.fd >= 0 {
		closeErr = unix.Close(r.fd)
	}
	// Drop all views used for I/O. Keep ownership of each mapping until
	// Munmap succeeds. Linux can reuse the descriptor even if Close failed.
	*r = ring{fd: -1, entries: r.entries, shared: r.shared}
	return errors.Join(closeErr, unmapRing(&r.entries), unmapRing(&r.shared))
}

func unmapRing(mapping *[]byte) error {
	if *mapping == nil {
		return nil
	}

	if err := unix.Munmap(*mapping); err != nil {
		return os.NewSyscallError("munmap io_uring", err)
	}

	*mapping = nil
	return nil
}
