//go:build linux

package uring

import (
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
	return q.submitOperation(ReadvAt(file, buffers, offset))
}

// SubmitWritevAt starts one positional write from successive buffers, at
// offset even when the regular file has O_APPEND. Length limits, completion
// counts, and ownership follow [Queue.SubmitReadvAt].
func (q *Queue) SubmitWritevAt(file *os.File, buffers [][]byte, offset int64) (RequestID, error) {
	return q.submitOperation(WritevAt(file, buffers, offset))
}

func (q *Queue) prepareVector(file *os.File, buffers [][]byte, offset int64, maxBytes int, operation uint8, flags uint32) (submission, error) {
	if file == nil || offset < 0 || !validVectorSize(buffers, maxBytes) {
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
	return fileSubmission(entry, req), nil
}

func validVectorSize(buffers [][]byte, maxBytes int) bool {
	if len(buffers) > maxVectors {
		return false
	}

	size := 0
	for _, buffer := range buffers {
		if len(buffer) > maxBytes-size {
			return false
		}

		size += len(buffer)
	}
	return size != 0
}
