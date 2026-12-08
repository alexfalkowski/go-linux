//go:build linux

package uring

import (
	"encoding/binary"
	"os"

	"golang.org/x/sys/unix"
)

// PollEvents is a Linux poll event mask. Poll and SubmitPoll accept the
// documented bits. Completions preserve all returned bits.
type PollEvents int

// Readable reports that a read may proceed (POLLIN).
const Readable PollEvents = unix.POLLIN

// Writable reports that a write may proceed (POLLOUT).
const Writable PollEvents = unix.POLLOUT

// Priority reports an exceptional condition (POLLPRI).
const Priority PollEvents = unix.POLLPRI

// PollError reports a file error (POLLERR).
const PollError PollEvents = unix.POLLERR

// Hangup reports peer closure (POLLHUP). Buffered data can remain readable.
const Hangup PollEvents = unix.POLLHUP

// ReadHangup reports that a stream peer closed its writing half (POLLRDHUP).
const ReadHangup PollEvents = unix.POLLRDHUP

// PollInvalid reports an invalid file (POLLNVAL) when returned in the event mask.
const PollInvalid PollEvents = unix.POLLNVAL

// Poll describes a one-shot readiness request with the contract of
// [Queue.SubmitPoll]. Use it with [LinkTimeout] to bound the request itself.
func Poll(file *os.File, interests PollEvents) Operation {
	return Operation{prepare: func(q *Queue, _ int) (submission, error) {
		const known = Readable | Writable | Priority | PollError | Hangup | ReadHangup | PollInvalid
		if file == nil || interests&^known != 0 {
			return submission{}, os.ErrInvalid
		}

		if err := q.checkCapacity(1); err != nil {
			return submission{}, err
		}

		fd, err := duplicateFile(file)
		if err != nil {
			return submission{}, err
		}

		// The poll mask occupies the first 16 bits in memory on both byte orders.
		var mask [4]byte
		binary.NativeEndian.PutUint16(mask[:2], uint16(interests)) //nolint:gosec // The validated interests fit in 16 bits.
		// A file's poll callback can block, for example on a FUSE daemon.
		entry := submissionEntry{opcode: opPollAdd, flags: sqeAsync, opFlags: binary.NativeEndian.Uint32(mask[:])}
		return fileSubmission(entry, &request{fd: fd}), nil
	}}
}

// PollEvents interprets the result of a poll request as an event mask. Match
// the completion to its request ID before using this method. A kernel poll
// failure has a zero mask. Readiness can include a file error or hangup.
func (c Completion) PollEvents() PollEvents {
	return PollEvents(c.N)
}

// SubmitPoll submits a one-shot readiness request without reading or writing file.
// A kernel worker performs the initial readiness check.
// Pass a combination of PollEvents bits. Linux also reports PollError,
// Hangup, ReadHangup, and PollInvalid regardless of the interest mask.
// A nil file or unknown interest matches os.ErrInvalid.
//
// A submitted poll occupies one queue slot and retains an independent file
// reference until the queue consumes its terminal completion. Closing the
// caller's file does not cancel the request. Use [Queue.SubmitCancel] to stop a pending poll
// before closing the queue. Closing the duplicate has the same POSIX record
// lock effect as [Queue.SubmitReadAt]. Readiness is advisory. The caller still
// owns the source file and controls subsequent I/O and its deadlines.
func (q *Queue) SubmitPoll(file *os.File, interests PollEvents) (RequestID, error) {
	return q.submitOperation(Poll(file, interests))
}
