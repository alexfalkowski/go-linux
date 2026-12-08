//go:build linux

package uring

import (
	"os"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/eventfd"
	"github.com/alexfalkowski/go-linux/v7/internal/eventcounter"
)

// RegisterEventFD directs future completion notifications to counter. Linux
// allows one registered counter per queue and returns EBUSY if one is already
// installed. A nil or zero counter matches os.ErrInvalid. A closed counter
// matches os.ErrClosed. The counter remains caller-owned on success and error.
//
// Linux holds its own reference to the counter. Closing the caller's counter
// leaves the registration installed. Notifications are advisory and may be
// coalesced. Read the counter separately, then drain ready completions with
// [Queue.WaitTimeout]. Reading either source does not consume the other.
func (q *Queue) RegisterEventFD(counter *eventfd.Counter) error {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return err
	}
	if counter == nil {
		return os.ErrInvalid
	}

	file := (*eventcounter.Counter)(counter).File()
	if file == nil {
		return os.ErrInvalid
	}

	conn, err := file.SyscallConn()
	if err != nil {
		return err
	}

	var registerErr error
	err = conn.Control(func(fd uintptr) {
		descriptor := int32(fd) //nolint:gosec // Linux file descriptors are signed 32-bit integers.
		_, registerErr = q.ring.register(registerEventFD, unsafe.Pointer(&descriptor), 1)
	})
	if err != nil {
		return os.ErrClosed
	}
	return registerErr
}

// UnregisterEventFD removes the queue's completion notification target.
// It leaves the caller's counter open, including any signals already posted
// or in flight. It returns ENXIO when no counter is registered.
// Closing the queue also releases its registration.
func (q *Queue) UnregisterEventFD() error {
	q.lockIO()
	defer q.unlockIO()

	if err := q.checkOpen(); err != nil {
		return err
	}

	_, err := q.ring.register(unregisterEventFD, nil, 0)
	return err
}
