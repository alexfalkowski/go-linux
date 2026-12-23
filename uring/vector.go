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

// SubmitReadvFixedAt reads from fileSlot at offset into successive slices of
// the currently registered buffer at bufferSlot. The request takes up to 1024
// slices with a total length from 1 byte through Linux's MAX_RW_COUNT
// (math.MaxInt32 rounded down to a page boundary). Empty slices are skipped.
// Every nonempty slice must lie wholly within that buffer's registered length,
// even if the underlying allocation is larger.
//
// Wait reports the total bytes transferred. Keep the backing storage available
// exclusively to the request until its completion is returned or Close drains
// the queue. The table ownership and direct I/O fork restriction follow
// [Queue.SubmitReadFixedAt]. The queue probes fixed-vector support on first use
// and returns EOPNOTSUPP if the kernel lacks the opcodes.
func (q *Queue) SubmitReadvFixedAt(fileSlot, bufferSlot int, buffers [][]byte, offset int64) (RequestID, error) {
	return q.submitOperation(ReadvFixedAt(fileSlot, bufferSlot, buffers, offset))
}

// SubmitWritevFixedAt writes successive slices of bufferSlot to fileSlot at
// offset, even when the file was opened with O_APPEND. Buffer bounds, length
// limits, completion counts, and ownership follow [Queue.SubmitReadvFixedAt].
func (q *Queue) SubmitWritevFixedAt(fileSlot, bufferSlot int, buffers [][]byte, offset int64) (RequestID, error) {
	return q.submitOperation(WritevFixedAt(fileSlot, bufferSlot, buffers, offset))
}

// ReadvFixedAt describes a vectored read using the submitting queue's
// registered slots, with the contract of [Queue.SubmitReadvFixedAt].
// Slice headers are captured when the operation is submitted.
func ReadvFixedAt(fileSlot, bufferSlot int, buffers [][]byte, offset int64) Operation {
	prepare := func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareFixedVector(fileSlot, bufferSlot, buffers, offset, maxBytes, opReadvFixed, 0)
	}
	return Operation{prepare: prepare}
}

// WritevFixedAt describes a vectored write using the submitting queue's
// registered slots, with the contract of [Queue.SubmitWritevFixedAt].
// Slice headers are captured when the operation is submitted.
func WritevFixedAt(fileSlot, bufferSlot int, buffers [][]byte, offset int64) Operation {
	prepare := func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareFixedVector(fileSlot, bufferSlot, buffers, offset, maxBytes, opWritevFixed, unix.RWF_NOAPPEND)
	}
	return Operation{prepare: prepare}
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
	entry := submissionEntry{
		opcode: operation, flags: sqeAsync, offset: uint64(offset),
		opFlags: flags,
	}
	staged := fileSubmission(entry, req)
	staged.pinVectors(vectors)
	return staged, nil
}

func (q *Queue) prepareFixedVector(fileSlot, bufferSlot int, buffers [][]byte, offset int64, maxBytes int, operation uint8, flags uint32) (submission, error) {
	validSlots := slotInTable(fileSlot, q.files) && slotInTable(bufferSlot, len(q.buffers))
	// Linux rejects a fixed-vector total above MAX_RW_COUNT.
	maxBytes = min(maxBytes, maxReadWriteCount())
	if !validSlots || offset < 0 || !validVectorSize(buffers, maxBytes) {
		return submission{}, os.ErrInvalid
	}

	fixed := q.buffers[bufferSlot]
	if fixed == nil || fixed.data == nil {
		return submission{}, os.ErrInvalid
	}

	vectors, err := fixedBufferVectors(fixed.data, buffers)
	if err != nil {
		return submission{}, err
	}
	if err := q.checkCapacity(1); err != nil {
		return submission{}, err
	}
	if err := q.ring.probeFixedVectorIO(); err != nil {
		return submission{}, err
	}

	entry := fixedEntry(fileSlot, bufferSlot, uint64(offset), operation, flags)
	staged := submission{entry: entry, request: &request{fd: -1, fixed: true}}
	staged.pinVectors(vectors)
	return staged, nil
}

func fixedBufferVectors(registered []byte, buffers [][]byte) ([]unix.Iovec, error) {
	base := uintptr(unsafe.Pointer(&registered[0]))
	vectors := make([]unix.Iovec, 0, len(buffers))
	for _, buffer := range buffers {
		if len(buffer) == 0 {
			// Linux rejects zero-length iovecs in the registered-buffer path.
			continue
		}

		start := uintptr(unsafe.Pointer(&buffer[0]))
		lastStart := len(registered) - len(buffer)
		if lastStart < 0 || start < base || start-base > uintptr(lastStart) {
			return nil, os.ErrInvalid
		}

		vector := unix.Iovec{Base: &buffer[0]}
		vector.SetLen(len(buffer))
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

func (s *submission) pinVectors(vectors []unix.Iovec) {
	s.request.pin.Pin(&vectors[0])
	activePins.Store(s.request, struct{}{})
	s.entry.address = uint64(uintptr(unsafe.Pointer(&vectors[0])))
	s.entry.length = uint32(len(vectors)) //nolint:gosec // maxVectors bounds the vector count.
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
