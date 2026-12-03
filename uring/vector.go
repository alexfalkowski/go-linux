//go:build linux

package uring

import (
	"math"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// UIO_MAXIOV from Linux's include/uapi/linux/uio.h.
	maxVectors = 1024
)

// SubmitReadvAt starts one positional read into successive buffers on a
// regular file. The request takes up to 1024 buffers and must have a total
// length between 1 and math.MaxInt32 bytes. Empty elements are allowed.
// The completion reports the total bytes transferred across the buffers.
//
// The queue captures the slice headers during submission. Keep each backing
// buffer untouched until Wait returns its completion or Close drains the
// queue. File borrowing, POSIX record locks, and the direct I/O fork
// restriction follow [Queue.SubmitReadAt].
func (q *Queue) SubmitReadvAt(file *os.File, buffers [][]byte, offset int64) (RequestID, error) {
	return q.submitVector(file, buffers, offset, opReadv, 0)
}

// SubmitWritevAt starts one positional write from successive buffers, at
// offset even when the regular file has O_APPEND. Length limits, completion
// counts, and ownership follow [Queue.SubmitReadvAt].
func (q *Queue) SubmitWritevAt(file *os.File, buffers [][]byte, offset int64) (RequestID, error) {
	return q.submitVector(file, buffers, offset, opWritev, unix.RWF_NOAPPEND)
}

func (q *Queue) submitVector(file *os.File, buffers [][]byte, offset int64, operation uint8, flags uint32) (RequestID, error) {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	if file == nil || offset < 0 || !validVectorSize(buffers) {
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
	vectors := make([]unix.Iovec, len(buffers))
	for index, buffer := range buffers {
		if len(buffer) != 0 {
			req.pin.Pin(&buffer[0])
			vectors[index].Base = &buffer[0]
			vectors[index].SetLen(len(buffer))
		}
	}
	req.pin.Pin(&vectors[0])
	activePins.Store(req, struct{}{})
	count := uint32(len(vectors)) //nolint:gosec // maxVectors bounds the vector count.
	entry := submissionEntry{
		opcode: operation, flags: sqeAsync, offset: uint64(offset),
		address: uint64(uintptr(unsafe.Pointer(&vectors[0]))), length: count, opFlags: flags,
	}
	return q.enqueueFile(entry, req)
}

func validVectorSize(buffers [][]byte) bool {
	if len(buffers) > maxVectors {
		return false
	}
	size := 0
	for _, buffer := range buffers {
		if len(buffer) > math.MaxInt32-size {
			return false
		}
		size += len(buffer)
	}
	return size != 0
}
