//go:build linux

package uring

import (
	"math"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	timeoutAbsolute = 1 << 0
	timeoutBoottime = 1 << 2
	timeoutRealtime = 1 << 3
)

// TimeoutClock selects the Linux clock used by an io_uring timeout.
type TimeoutClock uint8

// Monotonic excludes time spent suspended. It is the zero clock.
const Monotonic TimeoutClock = 0

// Boottime includes time spent suspended and does not wake a suspended system.
const Boottime TimeoutClock = 1

// Realtime is the wall clock. Absolute Realtime timeouts follow clock changes.
const Realtime TimeoutClock = 2

// TimeoutInstant is an absolute io_uring deadline in the selected Linux clock.
// For Monotonic and Boottime in a time namespace with an offset, kernels with
// io_uring time-namespace support use the namespace clock. Earlier kernels
// use the initial namespace's clock. Relative timeouts work with either.
// The zero value is an already elapsed deadline.
type TimeoutInstant struct {
	// Seconds counts whole seconds from the selected clock's origin.
	Seconds int64
	// Nanoseconds is the fractional part, in [0, 1e9).
	Nanoseconds int64
	// Clock selects the origin. Realtime uses the Unix epoch.
	Clock TimeoutClock
}

type kernelTimespec struct {
	seconds     int64
	nanoseconds int64
}

// TimeoutAfter describes a timer with the contract of [Queue.SubmitTimeout].
// As a soft link, its expiry breaks any subsequent links.
func TimeoutAfter(delay time.Duration, clock TimeoutClock) Operation {
	return relativeTimeout(opTimeout, delay, clock)
}

// TimeoutAt describes a timer with the contract of [Queue.SubmitTimeoutAt].
// As a soft link, its expiry breaks any subsequent links.
func TimeoutAt(deadline TimeoutInstant) Operation {
	return absoluteTimeout(opTimeout, deadline)
}

// LinkTimeout describes a one-shot timer for the immediately preceding
// operation in [Queue.SubmitLinked]. A nonnegative delay starts with that
// operation. If the operation finishes first, Linux disarms the timer and
// reports ECANCELED for it. On expiry Linux attempts to cancel the target.
// The timer completion reports ETIME or the kernel's cancellation race
// outcome. Always collect the target's separate completion.
func LinkTimeout(delay time.Duration, clock TimeoutClock) Operation {
	return relativeTimeout(opLinkTimeout, delay, clock)
}

// LinkTimeoutAt describes a [LinkTimeout] with an absolute deadline in the
// given clock. The timestamp follows [Queue.SubmitTimeoutAt].
func LinkTimeoutAt(deadline TimeoutInstant) Operation {
	return absoluteTimeout(opLinkTimeout, deadline)
}

// SubmitTimeout submits a one-shot timer with a nonnegative delay. Its
// completion reports ETIME on expiry. A zero delay expires immediately.
// Use [Queue.SubmitCancel] to cancel a pending timer by ID.
func (q *Queue) SubmitTimeout(delay time.Duration, clock TimeoutClock) (RequestID, error) {
	return q.submitOperation(TimeoutAfter(delay, clock))
}

// SubmitTimeoutAt submits a one-shot timer at an absolute deadline. Its
// completion and cancellation follow [Queue.SubmitTimeout]. The timestamp
// must fit in nonnegative signed 64-bit nanoseconds.
func (q *Queue) SubmitTimeoutAt(deadline TimeoutInstant) (RequestID, error) {
	return q.submitOperation(TimeoutAt(deadline))
}

func (q *Queue) prepareTimeout(opcode uint8, timespec kernelTimespec, clock TimeoutClock, flags uint32) (submission, error) {
	switch clock {
	case Monotonic:
	case Boottime:
		flags |= timeoutBoottime
	case Realtime:
		flags |= timeoutRealtime
	default:
		return submission{}, os.ErrInvalid
	}
	if err := q.checkCapacity(1); err != nil {
		return submission{}, err
	}

	req := &request{fd: -1}
	req.pin.Pin(&timespec)
	activePins.Store(req, struct{}{})
	entry := submissionEntry{
		opcode: opcode, fd: -1, length: 1,
		address: uint64(uintptr(unsafe.Pointer(&timespec))), opFlags: flags,
	}
	return submission{entry: entry, request: req}, nil
}

func relativeTimeout(opcode uint8, delay time.Duration, clock TimeoutClock) Operation {
	return Operation{prepare: func(q *Queue, _ int) (submission, error) {
		if delay < 0 {
			return submission{}, os.ErrInvalid
		}

		ts := timeoutTimespec(delay)
		return q.prepareTimeout(opcode, ts, clock, 0)
	}}
}

func absoluteTimeout(opcode uint8, deadline TimeoutInstant) Operation {
	return Operation{prepare: func(q *Queue, _ int) (submission, error) {
		seconds, nanoseconds := deadline.Seconds, deadline.Nanoseconds
		if seconds < 0 || nanoseconds < 0 || nanoseconds >= int64(time.Second) {
			return submission{}, os.ErrInvalid
		}
		if seconds > (math.MaxInt64-nanoseconds)/int64(time.Second) {
			return submission{}, unix.EOVERFLOW
		}

		ts := kernelTimespec{seconds: seconds, nanoseconds: nanoseconds}
		return q.prepareTimeout(opcode, ts, deadline.Clock, timeoutAbsolute)
	}}
}

func timeoutTimespec(delay time.Duration) kernelTimespec {
	return kernelTimespec{seconds: int64(delay / time.Second), nanoseconds: int64(delay % time.Second)}
}
