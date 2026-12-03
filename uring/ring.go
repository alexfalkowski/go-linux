//go:build linux

package uring

import (
	"errors"
	"os"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Linux 7.0 include/uapi/linux/io_uring.h. x/sys supplies the syscall
// numbers but does not declare the queue layouts or their constants.
const (
	setupNoSQArray = 1 << 16
	featSingleMmap = 1 << 0
	enterGetEvents = 1 << 0
	sqeFixedFile   = 1 << 0
	sqeAsync       = 1 << 4
	opReadv        = 1
	opWritev       = 2
	opFsync        = 3
	opReadFixed    = 4
	opWriteFixed   = 5
	opAsyncCancel  = 14
	opRead         = 22
	opWrite        = 23
	offSQRing      = 0
	offSQEs        = 0x10000000
	maxDepth       = 32768
)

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

var (
	_ [120]byte = [unsafe.Sizeof(ringParams{})]byte{}
	_ [64]byte  = [unsafe.Sizeof(submissionEntry{})]byte{}
	_ [16]byte  = [unsafe.Sizeof(completionEntry{})]byte{}
)

type ring struct {
	shared, entries []byte
	sqHead, sqTail  *uint32
	cqHead, cqTail  *uint32
	sqes            []submissionEntry
	cqes            []completionEntry
	fd              int
	sqMask, cqMask  uint32
	fixedIOProbed   bool
	cancelProbed    bool
}

func openRing(depth uint32) (ring, error) {
	params := ringParams{flags: setupNoSQArray}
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
		sqHead: (*uint32)(unsafe.Pointer(&shared[params.sq.head])),
		sqTail: (*uint32)(unsafe.Pointer(&shared[params.sq.tail])),
		cqHead: (*uint32)(unsafe.Pointer(&shared[params.cq.head])),
		cqTail: (*uint32)(unsafe.Pointer(&shared[params.cq.tail])),
		sqes:   unsafe.Slice((*submissionEntry)(unsafe.Pointer(&entries[0])), params.sqEntries),
		cqes:   unsafe.Slice((*completionEntry)(unsafe.Pointer(&shared[cqeOffset])), params.cqEntries),
		sqMask: params.sqEntries - 1,
		cqMask: params.cqEntries - 1,
	}, nil
}

func (r *ring) submit(entry submissionEntry) error {
	tail := atomic.LoadUint32(r.sqTail)
	r.sqes[tail&r.sqMask] = entry
	// Publish the SQE before the kernel can read it.
	atomic.StoreUint32(r.sqTail, tail+1)

	count, _, errno := unix.Syscall6(unix.SYS_IO_URING_ENTER, uintptr(r.fd), 1, 0, 0, 0, 0)
	submitted := errno == 0 && count == 1
	if submitted || atomic.LoadUint32(r.sqHead) == tail+1 {
		return nil
	}

	// There is no SQ polling thread. An unconsumed SQE can be withdrawn
	// after enter returns, before its file and buffer are released.
	atomic.StoreUint32(r.sqTail, tail)
	if errno != 0 {
		return os.NewSyscallError("io_uring_enter submit", errno)
	}

	return os.NewSyscallError("io_uring_enter submit", unix.EIO)
}

func (r *ring) nextCompletion() (completionEntry, error) {
	head := atomic.LoadUint32(r.cqHead)
	for atomic.LoadUint32(r.cqTail) == head {
		_, _, errno := unix.Syscall6(unix.SYS_IO_URING_ENTER, uintptr(r.fd), 0, 1, enterGetEvents, 0, 0)
		if errno != 0 && errno != unix.EINTR {
			return completionEntry{}, os.NewSyscallError("io_uring_enter wait", errno)
		}
	}

	// Load the CQ tail before reading the CQE and copy it before returning
	// the slot to the kernel.
	entry := r.cqes[head&r.cqMask]
	atomic.StoreUint32(r.cqHead, head+1)
	return entry, nil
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
