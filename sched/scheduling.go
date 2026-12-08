//go:build linux

package sched

import (
	"math"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Scheduling observes the calling OS thread's CPU policy. For sequences
// involving the same thread, lock the goroutine to its OS thread.
func Scheduling() (Attributes, error) {
	return getScheduling(0)
}

// SetScheduling sets the calling OS thread's CPU policy and parameters.
// Perform thread-affine mutations on a dedicated locked goroutine and keep
// it locked until it exits. Linux owns permission and admission decisions.
func SetScheduling(attributes Attributes) error {
	return setScheduling(0, attributes)
}

// Policy identifies a Linux CPU scheduling policy. Reads preserve policies
// added by newer kernels.
type Policy uint32

// Normal is the standard time-sharing policy (SCHED_NORMAL, also SCHED_OTHER).
const Normal Policy = unix.SCHED_NORMAL

// Batch is the time-sharing policy for CPU-intensive background work.
const Batch Policy = unix.SCHED_BATCH

// Idle is the CPU policy for very low-priority work.
const Idle Policy = unix.SCHED_IDLE

// FIFO is the first-in, first-out real-time policy.
const FIFO Policy = unix.SCHED_FIFO

// RoundRobin is the real-time policy with round-robin timeslices.
const RoundRobin Policy = unix.SCHED_RR

// Deadline reserves CPU bandwidth using a runtime, deadline, and period.
const Deadline Policy = unix.SCHED_DEADLINE

// Ext identifies a thread configured for SCHED_EXT. Configure its BPF
// scheduler and opt threads into it using an external scheduler.
const Ext Policy = unix.SCHED_EXT

// SchedulingFlags controls independent scheduling attributes.
type SchedulingFlags uint64

// ResetOnFork resets real-time and deadline children to Normal with nice
// zero. It also resets negative nice values, custom time slices, and task
// utilization clamps in children. Linux clears the flag in the child.
// A Deadline thread without this flag gets EAGAIN from fork or clone.
const ResetOnFork SchedulingFlags = unix.SCHED_FLAG_RESET_ON_FORK

// Reclaim enables deadline bandwidth reclaim.
const Reclaim SchedulingFlags = unix.SCHED_FLAG_RECLAIM

// DeadlineOverrun enables SIGXCPU notifications on runtime overruns.
// Linux delivers the signal to the process.
const DeadlineOverrun SchedulingFlags = unix.SCHED_FLAG_DL_OVERRUN

// SetUtilMin applies UtilMin in a scheduling update.
const SetUtilMin SchedulingFlags = unix.SCHED_FLAG_UTIL_CLAMP_MIN

// SetUtilMax applies UtilMax in a scheduling update.
const SetUtilMax SchedulingFlags = unix.SCHED_FLAG_UTIL_CLAMP_MAX

// AttributeSize is the size in bytes of a Linux scheduling attribute prefix.
type AttributeSize uint32

// AttributesV0 is the original prefix, without utilization clamps.
const AttributesV0 AttributeSize = 48

// AttributesV1 includes utilization clamps and is the default for writes.
const AttributesV1 AttributeSize = 56

// ResetUtilization restores the kernel default for a selected clamp.
const ResetUtilization = -1

// Scheduling observes thread's CPU policy. An invalid ID matches [os.ErrInvalid].
func (thread ThreadID) Scheduling() (Attributes, error) {
	if !thread.valid() {
		return Attributes{}, os.NewSyscallError("sched_getattr", os.ErrInvalid)
	}

	return getScheduling(thread)
}

// SetScheduling sets thread's CPU policy and parameters. An invalid ID or
// out-of-domain attributes match [os.ErrInvalid]. Keep the target thread alive
// through the operation. Linux errors, including EPERM and EBUSY, are preserved.
func (thread ThreadID) SetScheduling(attributes Attributes) error {
	if !thread.valid() {
		return os.NewSyscallError("sched_setattr", os.ErrInvalid)
	}

	return setScheduling(thread, attributes)
}

// Attributes contains CPU policy and its parameters. Zero requests Normal
// scheduling with nice zero and the default time slice.
type Attributes struct {
	// Flags selects scheduling options on writes. Reads contain only the flags
	// Linux reports, which may be a subset of those requested.
	Flags SchedulingFlags

	// Runtime sets the CPU budget for Deadline or the time slice for Normal
	// and Batch. A zero time slice selects the default. Linux may adjust the
	// time slice and can also report one for Idle.
	Runtime time.Duration

	// Deadline is the relative deadline for each job of a Deadline task.
	// It must be at least Runtime.
	Deadline time.Duration

	// Period is the interval between successive Deadline budgets. Zero uses
	// Deadline, and a positive period must be at least Deadline.
	Period time.Duration

	// Size selects an ABI prefix for writes. Zero selects [AttributesV1].
	// Reads report how many bytes Linux copied into the supported prefix.
	Size AttributeSize

	// Policy selects the CPU scheduling policy. Zero selects [Normal].
	Policy Policy

	// Nice sets the time-sharing priority for Normal and Batch, from -20
	// (highest) through 19. Linux can also report a nice value for Idle.
	Nice int32

	// Priority applies to FIFO and RoundRobin and ranges from 1 through 99.
	Priority uint32

	// UtilMin reports the requested minimum utilization, scaled from 0
	// through 1024. With [SetUtilMin], supply a value in that range or
	// [ResetUtilization] to restore the default.
	UtilMin int32

	// UtilMax reports the requested maximum utilization, scaled from 0
	// through 1024. With [SetUtilMax], supply a value in that range or
	// [ResetUtilization] to restore the default.
	UtilMax int32
}

func (a Attributes) valid() bool {
	const clampFlags = SetUtilMin | SetUtilMax
	const deadlineFlags = Reclaim | DeadlineOverrun
	const knownFlags = ResetOnFork | deadlineFlags | clampFlags

	validSize := a.Size == 0 || a.Size == AttributesV0 || a.Size == AttributesV1
	clampsFit := a.Flags&clampFlags == 0 || a.Size != AttributesV0
	if !validSize || !clampsFit || a.Flags&^knownFlags != 0 {
		return false
	}
	if a.Policy != Deadline && a.hasDeadlineParameters() {
		return false
	}

	return a.validUtilization() && a.validPolicyParameters()
}

func (a Attributes) hasDeadlineParameters() bool {
	return a.Deadline != 0 || a.Period != 0 || a.Flags&(Reclaim|DeadlineOverrun) != 0
}

func (a Attributes) validPolicyParameters() bool {
	switch a.Policy {
	case Deadline:
		return a.validDeadline()
	case Normal, Batch:
		return a.validTimeSharing()
	case Idle:
		return a.Nice == 0 && a.Priority == 0 && a.Runtime == 0
	case FIFO, RoundRobin:
		return a.validRealtime()
	default:
		return false
	}
}

func (a Attributes) validDeadline() bool {
	validBudget := a.Runtime >= 1024 && a.Runtime <= a.Deadline
	validPeriod := a.Period == 0 || a.Period >= a.Deadline
	return validBudget && validPeriod && a.Nice == 0 && a.Priority == 0
}

func (a Attributes) validTimeSharing() bool {
	validNice := a.Nice >= -20 && a.Nice <= 19
	return validNice && a.Priority == 0 && a.Runtime >= 0
}

func (a Attributes) validRealtime() bool {
	validPriority := a.Priority >= 1 && a.Priority <= 99
	return validPriority && a.Nice == 0 && a.Runtime == 0
}

func (a Attributes) validUtilization() bool {
	setMin := a.Flags&SetUtilMin != 0
	setMax := a.Flags&SetUtilMax != 0
	validMin := !setMin || validUtilization(a.UtilMin)
	validMax := !setMax || validUtilization(a.UtilMax)
	setsClampRange := setMin && setMax && a.UtilMin != ResetUtilization && a.UtilMax != ResetUtilization
	return validMin && validMax && (!setsClampRange || a.UtilMin <= a.UtilMax)
}

//nolint:gosec // Bounds checks ensure the kernel values fit the public types.
func getScheduling(thread ThreadID) (Attributes, error) {
	attr, err := unix.SchedGetAttr(int(thread), 0)
	if err != nil {
		return Attributes{}, os.NewSyscallError("sched_getattr", err)
	}

	durationOverflow := attr.Runtime > math.MaxInt64 || attr.Deadline > math.MaxInt64 || attr.Period > math.MaxInt64
	clampOverflow := attr.Util_min > math.MaxInt32 || attr.Util_max > math.MaxInt32
	if durationOverflow || clampOverflow {
		return Attributes{}, os.NewSyscallError("sched_getattr", unix.EOVERFLOW)
	}

	return Attributes{
		Size:     AttributeSize(attr.Size),
		Policy:   Policy(attr.Policy),
		Flags:    SchedulingFlags(attr.Flags),
		Nice:     attr.Nice,
		Priority: attr.Priority,
		Runtime:  time.Duration(attr.Runtime),
		Deadline: time.Duration(attr.Deadline),
		Period:   time.Duration(attr.Period),
		UtilMin:  int32(attr.Util_min),
		UtilMax:  int32(attr.Util_max),
	}, nil
}

//nolint:gosec // Validation excludes negative durations and clamp encoding handles the reset sentinel.
func setScheduling(thread ThreadID, attributes Attributes) error {
	if !attributes.valid() {
		return os.NewSyscallError("sched_setattr", os.ErrInvalid)
	}

	size := attributes.Size
	if size == 0 {
		size = AttributesV1
	}

	attr := unix.SchedAttr{
		Size:     uint32(size),
		Policy:   uint32(attributes.Policy),
		Flags:    uint64(attributes.Flags),
		Nice:     attributes.Nice,
		Priority: attributes.Priority,
		Runtime:  uint64(attributes.Runtime),
		Deadline: uint64(attributes.Deadline),
		Period:   uint64(attributes.Period),
	}
	if attributes.Flags&SetUtilMin != 0 {
		attr.Util_min = encodeUtilization(attributes.UtilMin)
	}
	if attributes.Flags&SetUtilMax != 0 {
		attr.Util_max = encodeUtilization(attributes.UtilMax)
	}
	if attr.Size != unix.SizeofSchedAttr {
		// x/sys sets Size to the full structure size for every call.
		_, _, errno := unix.Syscall(unix.SYS_SCHED_SETATTR, uintptr(thread), uintptr(unsafe.Pointer(&attr)), 0)
		if errno != 0 {
			return os.NewSyscallError("sched_setattr", errno)
		}
		return nil
	}

	return os.NewSyscallError("sched_setattr", unix.SchedSetAttr(int(thread), &attr, 0))
}

func validUtilization(value int32) bool {
	return value >= ResetUtilization && value <= 1024
}

func encodeUtilization(value int32) uint32 {
	if value == ResetUtilization {
		return math.MaxUint32
	}

	return uint32(value) //nolint:gosec // Validated clamp values other than the reset sentinel range from 0 to 1024.
}
