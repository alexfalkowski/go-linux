//go:build linux

package uring

import (
	"errors"
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// ReadAt describes a positional read with the contract of [Queue.SubmitReadAt].
func ReadAt(file *os.File, buffer []byte, offset int64) Operation {
	return Operation{prepare: func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareIO(file, buffer, offset, maxBytes, opRead, 0)
	}}
}

// WriteAt describes a positional write with the contract of [Queue.SubmitWriteAt].
func WriteAt(file *os.File, buffer []byte, offset int64) Operation {
	return Operation{prepare: func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareIO(file, buffer, offset, maxBytes, opWrite, unix.RWF_NOAPPEND)
	}}
}

// ReadvAt describes a vectored read with the contract of [Queue.SubmitReadvAt].
func ReadvAt(file *os.File, buffers [][]byte, offset int64) Operation {
	return Operation{prepare: func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareVector(file, buffers, offset, maxBytes, opReadv, 0)
	}}
}

// WritevAt describes a vectored write with the contract of [Queue.SubmitWritevAt].
func WritevAt(file *os.File, buffers [][]byte, offset int64) Operation {
	return Operation{prepare: func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareVector(file, buffers, offset, maxBytes, opWritev, unix.RWF_NOAPPEND)
	}}
}

// ReadFixedAt describes a read using the submitting queue's registered slots,
// with the contract of [Queue.SubmitReadFixedAt].
func ReadFixedAt(fileSlot, bufferSlot, length int, offset int64) Operation {
	return Operation{prepare: func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareFixed(fileSlot, bufferSlot, length, offset, maxBytes, opReadFixed, 0)
	}}
}

// WriteFixedAt describes a write using the submitting queue's registered slots,
// with the contract of [Queue.SubmitWriteFixedAt].
func WriteFixedAt(fileSlot, bufferSlot, length int, offset int64) Operation {
	return Operation{prepare: func(q *Queue, maxBytes int) (submission, error) {
		return q.prepareFixed(fileSlot, bufferSlot, length, offset, maxBytes, opWriteFixed, unix.RWF_NOAPPEND)
	}}
}

// Sync describes a whole-file sync with the contract of [Queue.SubmitSync].
func Sync(file *os.File, mode SyncMode) Operation {
	return Operation{prepare: func(q *Queue, _ int) (submission, error) {
		return q.prepareSync(file, mode)
	}}
}

// Operation describes one request for [Queue.SubmitBatch] or
// [Queue.SubmitLinked]. Construct it with the corresponding package function.
// The zero value is invalid. Resource borrowing and validation take place at
// submission.
type Operation struct {
	prepare func(q *Queue, maxBytes int) (submission, error)
}

type submission struct {
	request *request
	entry   submissionEntry
}

// SubmitBatch submits one or more independent operations in one io_uring_enter
// call. Each operation occupies one queue slot. Wait returns completions in
// kernel completion order. A short transfer or failure leaves the other
// operations free to complete. Use [Queue.SubmitLinked] for link timeouts
// and requests that depend on earlier results.
//
// IDs match the operations in input order. If Linux accepts only a prefix,
// SubmitBatch returns the accepted IDs and a submission error. Collect those
// completions or drain them with Close. The usual file and buffer lifetimes
// apply to every accepted request. Capacity, validation, or staging failures
// return no IDs and submit nothing. An empty batch, a zero-value operation,
// or a link timeout returns os.ErrInvalid when validation reaches that input.
func (q *Queue) SubmitBatch(operations ...Operation) ([]RequestID, error) {
	return q.submitOperations(operations, false)
}

// SubmitLinked submits at least two operations as one Linux soft-link chain.
// Each operation uses one queue slot and produces a separate completion.
// Linux executes linked operations in order, with link timeouts running
// alongside their targets. A failed operation or an I/O transfer shorter than
// requested cancels the remaining links with ECANCELED. The short transfer
// itself still reports its byte count. A link timeout disarmed by a successful
// target reports ECANCELED and lets the chain continue. Earlier effects can persist.
// An I/O operation with a successor must fit within Linux's MAX_RW_COUNT
// (math.MaxInt32 rounded down to a page boundary), or submission returns os.ErrInvalid.
// Wait returns kernel completion order. Match results by ID, especially
// when collecting a link timeout or completions from unrelated submissions.
//
// IDs match the operations in submission order. If Linux accepts only a
// prefix, the result contains the IDs of that prefix and a submission error.
// The prefix can execute and the caller must still collect its completions
// or drain them with Close. Validation or staging failures return no IDs.
func (q *Queue) SubmitLinked(operations ...Operation) ([]RequestID, error) {
	return q.submitOperations(operations, true)
}

func (q *Queue) submitOperations(operations []Operation, linked bool) ([]RequestID, error) {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return nil, err
	}
	minimum := 1
	if linked {
		minimum = 2
	}
	if len(operations) < minimum {
		return nil, os.ErrInvalid
	}

	if err := q.checkCapacity(len(operations)); err != nil {
		return nil, err
	}

	entries, requests, err := q.stageOperations(operations, linked)
	if err != nil {
		return nil, err
	}

	consumed, err := q.ring.submit(entries)
	if err != nil {
		ids := q.trackOperations(entries[:consumed], requests[:consumed])
		return ids, errors.Join(err, releaseRequests(requests[consumed:]))
	}

	return q.trackOperations(entries, requests), nil
}

func (q *Queue) stageOperations(operations []Operation, linked bool) ([]submissionEntry, []*request, error) {
	entries := make([]submissionEntry, len(operations))
	requests := make([]*request, 0, len(operations))
	for index, operation := range operations {
		if operation.prepare == nil {
			return nil, nil, errors.Join(os.ErrInvalid, releaseRequests(requests))
		}

		hasLinkedSuccessor := linked && index < len(operations)-1
		maxBytes := math.MaxInt32
		var linkFlag uint8
		if hasLinkedSuccessor {
			// Linux compares a linked result with the length after it caps the transfer.
			maxBytes = maxReadWriteCount()
			linkFlag = sqeLink
		}
		staged, err := operation.prepare(q, maxBytes)
		if err != nil {
			return nil, nil, errors.Join(err, releaseRequests(requests))
		}

		requests = append(requests, staged.request)
		previousCanHaveTimeout := linked && index > 0 && entries[index-1].opcode != opLinkTimeout
		if staged.entry.opcode == opLinkTimeout && !previousCanHaveTimeout {
			return nil, nil, errors.Join(os.ErrInvalid, releaseRequests(requests))
		}
		staged.entry.flags |= linkFlag
		staged.entry.userData = uint64(q.nextID) + uint64(index) + 1
		entries[index] = staged.entry
	}
	return entries, requests, nil
}

func (q *Queue) trackOperations(entries []submissionEntry, requests []*request) []RequestID {
	if len(entries) == 0 {
		return nil
	}

	ids := make([]RequestID, len(entries))
	for index, entry := range entries {
		id := RequestID(entry.userData)
		q.track(id, requests[index])
		ids[index] = id
	}
	q.nextID = ids[len(ids)-1]
	return ids
}

func releaseRequests(requests []*request) error {
	var err error
	for _, req := range requests {
		err = errors.Join(err, req.release())
	}
	return err
}
