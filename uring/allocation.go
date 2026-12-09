//go:build linux

package uring

import (
	"os"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/filealloc"
)

// Fallocate describes a file range operation with the contract of [Queue.SubmitFallocate].
func Fallocate(f *os.File, mode file.AllocationMode, offset, length int64) Operation {
	return Operation{prepare: func(q *Queue, _ int) (submission, error) {
		return q.prepareFallocate(f, mode, offset, length)
	}}
}

// SubmitFallocate applies mode to length bytes starting at offset on a regular
// file. It accepts the modes and ranges of [file.Fallocate]. Linux reports
// filesystem and file access errors in Completion.Err. The byte count is zero.
// Coordinate overlapping I/O and range changes, or order them with [Queue.SubmitLinked].
//
// File borrowing and POSIX record-lock effects follow [Queue.SubmitReadAt].
func (q *Queue) SubmitFallocate(f *os.File, mode file.AllocationMode, offset, length int64) (RequestID, error) {
	return q.submitOperation(Fallocate(f, mode, offset, length))
}

func (q *Queue) prepareFallocate(f *os.File, mode file.AllocationMode, offset, length int64) (submission, error) {
	if f == nil {
		return submission{}, os.ErrInvalid
	}
	if err := filealloc.Validate(uint32(mode), offset, length); err != nil {
		return submission{}, err
	}
	if err := q.checkCapacity(1); err != nil {
		return submission{}, err
	}

	fd, err := duplicateRegularFile(f)
	if err != nil {
		return submission{}, err
	}

	// IORING_OP_FALLOCATE puts the byte length in addr and the mode in len.
	entry := submissionEntry{
		opcode:  opFallocate,
		offset:  uint64(offset), //nolint:gosec // Validation rejects negative offsets.
		address: uint64(length), //nolint:gosec // Validation requires a positive length.
		length:  uint32(mode),
	}
	return fileSubmission(entry, &request{fd: fd}), nil
}
