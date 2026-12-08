//go:build linux

package uring

import "os"

// SyncMode selects which file metadata must be synchronized with file data.
type SyncMode uint32

// SyncAll synchronizes data and file metadata, like fsync. It is the zero mode.
const SyncAll SyncMode = 0

// SyncData synchronizes data and the metadata needed to retrieve it, like fdatasync.
const SyncData SyncMode = 1 // IORING_FSYNC_DATASYNC

// SubmitSync starts a whole-file sync on a regular file. Wait reports the
// outcome in Completion.Err with a zero byte count. To sync a write, consume
// its successful completion before submitting the sync, or use [Queue.SubmitLinked]
// with [Sync]. Syncing a file does not synchronize its directory entry.
//
// File borrowing and POSIX record-lock effects follow [Queue.SubmitReadAt].
func (q *Queue) SubmitSync(file *os.File, mode SyncMode) (RequestID, error) {
	return q.submitOperation(Sync(file, mode))
}

func (q *Queue) prepareSync(file *os.File, mode SyncMode) (submission, error) {
	validMode := mode == SyncAll || mode == SyncData
	if file == nil || !validMode {
		return submission{}, os.ErrInvalid
	}

	if err := q.checkCapacity(1); err != nil {
		return submission{}, err
	}

	fd, err := duplicateRegularFile(file)
	if err != nil {
		return submission{}, err
	}

	entry := submissionEntry{opcode: opFsync, opFlags: uint32(mode)}
	return fileSubmission(entry, &request{fd: fd}), nil
}
