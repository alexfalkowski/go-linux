//go:build linux

package file

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// Fdatasync synchronizes the file's data and the metadata needed to retrieve
// that data, such as its size. Use [os.File.Sync] to also synchronize other file
// metadata, and synchronize the containing directory separately when a new or
// renamed entry needs to be durable.
//
// The file is borrowed and its offset is preserved. A nil or zero file matches
// os.ErrInvalid, and a closed file matches os.ErrClosed. Errors use *os.PathError
// and preserve errno. The call may block without a deadline.
func Fdatasync(f *os.File) error {
	return syncFile(f, "fdatasync", unix.Fdatasync)
}

// SyncFS synchronizes pending data and metadata across the filesystem
// containing f. A regular file or directory can identify the filesystem.
// Linux can report writeback errors from elsewhere on that filesystem.
// Duplicated handles share the record of which errors Linux has reported.
//
// The file is borrowed and its offset is preserved. A nil or zero file matches
// os.ErrInvalid, and a closed file matches os.ErrClosed. Errors use *os.PathError
// and preserve errno. The call may block without a deadline.
func SyncFS(f *os.File) error {
	return syncFile(f, "syncfs", unix.Syncfs)
}

// SyncRange requests page-cache writeback or waits for writeback on length
// bytes starting at offset. Linux works at page granularity. A zero length
// covers the range from offset through EOF. Use [Fdatasync] or [os.File.Sync]
// for crash durability. Range writeback covers page-cache data only.
//
// The file is borrowed and its offset is preserved. The call may block even
// with [Writeback] alone. A nil or zero file, unknown flags, negative offset
// or length, or a range end beyond [math.MaxInt64] matches [os.ErrInvalid].
// With valid arguments, a closed file matches [os.ErrClosed]. Errors use
// [os.PathError] and preserve errno returned by Linux.
func SyncRange(f *os.File, flags SyncRangeFlags, offset, length int64) error {
	const op = "sync_file_range"
	if f == nil || *f == (os.File{}) {
		return &os.PathError{Op: op, Err: os.ErrInvalid}
	}

	unknownFlags := flags &^ (WaitBefore | Writeback | WaitAfter)
	invalidRange := offset < 0 || length < 0 || offset > math.MaxInt64-length
	if unknownFlags != 0 || invalidRange {
		return &os.PathError{Op: op, Path: f.Name(), Err: os.ErrInvalid}
	}

	operation := func(fd int) error {
		return unix.SyncFileRange(fd, offset, length, int(flags))
	}
	if err := control(f, operation); err != nil {
		return &os.PathError{Op: op, Path: f.Name(), Err: err}
	}
	return nil
}

// SyncRangeFlags selects any combination of writeback and wait operations.
// Zero checks the file and range without requesting or waiting for writeback.
type SyncRangeFlags uint32

// WaitBefore waits for outstanding writeback in the range before new writeback.
const WaitBefore SyncRangeFlags = unix.SYNC_FILE_RANGE_WAIT_BEFORE

// Writeback starts writeback for dirty pages in the range with no writeback
// in progress.
const Writeback SyncRangeFlags = unix.SYNC_FILE_RANGE_WRITE

// WaitAfter waits for outstanding writeback in the range after the writeback
// request, if any.
const WaitAfter SyncRangeFlags = unix.SYNC_FILE_RANGE_WAIT_AFTER

func syncFile(f *os.File, op string, operation func(int) error) error {
	if f == nil || *f == (os.File{}) {
		return &os.PathError{Op: op, Err: os.ErrInvalid}
	}

	if err := control(f, operation); err != nil {
		return &os.PathError{Op: op, Path: f.Name(), Err: err}
	}
	return nil
}
