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
// its successful completion before submitting the sync. Syncing a file
// does not synchronize its directory entry.
//
// File borrowing and POSIX record-lock effects follow [Queue.SubmitReadAt].
func (q *Queue) SubmitSync(file *os.File, mode SyncMode) (RequestID, error) {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return 0, err
	}
	validMode := mode == SyncAll || mode == SyncData
	if file == nil || !validMode {
		return 0, os.ErrInvalid
	}
	if err := q.checkCapacity(); err != nil {
		return 0, err
	}

	fd, err := duplicateRegularFile(file)
	if err != nil {
		return 0, err
	}

	entry := submissionEntry{opcode: opFsync, opFlags: uint32(mode)}
	return q.enqueueFile(entry, &request{fd: fd})
}
