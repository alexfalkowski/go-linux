//go:build linux

package mqueue

import (
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// Access selects which message operations an open handle permits.
type Access uint8

// ReadWrite permits both sending and receiving. It is the zero value.
const ReadWrite Access = 0

// ReadOnly permits receiving messages.
const ReadOnly Access = 1

// WriteOnly permits sending messages.
const WriteOnly Access = 2

// BlockingMode selects how a send to a full queue or a receive from an empty
// queue behaves.
type BlockingMode uint8

// Blocking waits in the kernel for space or a message. It is the zero value.
const Blocking BlockingMode = 0

// Nonblocking reports EAGAIN immediately when space or a message is unavailable.
const Nonblocking BlockingMode = 1

// OpenOptions selects the behavior of the new handle. The zero value permits
// blocking sends and receives.
type OpenOptions struct {
	// Access selects the allowed message operations.
	Access Access
	// Blocking selects the initial behavior when an operation needs to wait.
	Blocking BlockingMode
}

// Limits defines a new queue's capacity. Two zero values select the IPC
// namespace's defaults. Otherwise both fields must be positive.
type Limits struct {
	// MaxMessages is the maximum number of queued messages.
	MaxMessages int
	// MessageSize is the maximum message size in bytes.
	MessageSize int
}

// CreateOptions selects the behavior and permissions of a new named queue.
type CreateOptions struct {
	// Limits selects the capacity of the queue for all handles.
	Limits Limits
	// Permissions contains the Unix permission bits, with the current umask
	// applied by Linux. Zero grants no access through permission bits.
	Permissions fs.FileMode
	// Open selects the behavior of the returned handle.
	Open OpenOptions
}

// Attributes is a snapshot of the queue capacity, depth, and this open file
// description's status flags.
type Attributes struct {
	// Limits reports the effective capacity, including defaults chosen by Linux.
	Limits Limits
	// UnknownFlags preserves status bits other than O_NONBLOCK.
	UnknownFlags uint
	// Messages is the number of messages in the queue at the snapshot.
	Messages int
	// Nonblocking reports whether operations return EAGAIN instead of waiting.
	Nonblocking bool
}

// Priority sorts higher values first. Linux accepts values 0 through 32767.
type Priority uint32

func (options OpenOptions) flags() (int, error) {
	var access int
	switch options.Access {
	case ReadWrite:
		access = unix.O_RDWR
	case ReadOnly:
		access = unix.O_RDONLY
	case WriteOnly:
		access = unix.O_WRONLY
	default:
		return 0, os.ErrInvalid
	}
	blocking, err := options.Blocking.flags()
	if err != nil {
		return 0, err
	}
	return access | blocking, nil
}

func (mode BlockingMode) flags() (int, error) {
	switch mode {
	case Blocking:
		return 0, nil
	case Nonblocking:
		return unix.O_NONBLOCK, nil
	default:
		return 0, os.ErrInvalid
	}
}
