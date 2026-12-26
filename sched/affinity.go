//go:build linux

package sched

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// CurrentThreadID returns the ID of the calling OS thread. Lock the goroutine
// to its thread before obtaining the ID if subsequent work relies on that
// association.
func CurrentThreadID() ThreadID {
	return ThreadID(unix.Gettid())
}

// Affinity reports the effective CPU set of the calling OS thread. When a
// sequence depends on one thread, call it from a locked goroutine.
func Affinity() (CPUSet, error) {
	return getAffinity(0)
}

// SetAffinity requests a CPU set for the calling OS thread. Call it from a
// dedicated locked goroutine and keep the goroutine locked until it exits.
// Linux can intersect the request with its CPU and cpuset restrictions. Use
// [Affinity] to observe the result. An empty request reaches Linux, which
// reports EINVAL when no eligible CPU remains.
func SetAffinity(set CPUSet) error {
	return setAffinity(0, set)
}

// SetAffinityCPUs builds a [CPUSet] with [NewCPUSet] and applies it to the
// calling OS thread with [SetAffinity]. Use a dedicated locked goroutine and
// keep it locked until it exits. IDs outside 0 through 65535 leave affinity
// unchanged. Linux can exclude unavailable CPUs from the effective set.
func SetAffinityCPUs(cpus ...int) error {
	set, err := NewCPUSet(cpus...)
	if err != nil {
		return err
	}

	return SetAffinity(set)
}

// ThreadID is a numeric Linux thread ID in the caller's PID namespace. It can
// be reused after a thread exits. Explicit operations require a positive ID
// representable as a signed 32-bit Linux pid_t.
type ThreadID int

// Affinity reports the effective CPU set of thread. An invalid ID matches
// [os.ErrInvalid]. Linux reports ESRCH if the ID has no live thread.
func (thread ThreadID) Affinity() (CPUSet, error) {
	if !thread.valid() {
		return CPUSet{}, os.NewSyscallError("sched_getaffinity", os.ErrInvalid)
	}

	return getAffinity(thread)
}

// SetAffinity requests a CPU set for thread with the same kernel restrictions
// as [SetAffinity]. An invalid ID matches [os.ErrInvalid]. Coordinate with
// the target's owner to keep the thread alive for the operation.
func (thread ThreadID) SetAffinity(set CPUSet) error {
	if !thread.valid() {
		return os.NewSyscallError("sched_setaffinity", os.ErrInvalid)
	}

	return setAffinity(thread, set)
}

func (thread ThreadID) valid() bool {
	return thread > 0 && thread <= math.MaxInt32
}

func getAffinity(thread ThreadID) (CPUSet, error) {
	for capacity := 64; ; capacity *= 2 {
		mask := unix.NewCPUSet(capacity)
		if err := unix.SchedGetaffinityDynamic(int(thread), mask); err != nil {
			// Linux returns EINVAL if the aligned buffer is too small.
			if err == unix.EINVAL && capacity < maxCPUs {
				continue
			}

			return CPUSet{}, os.NewSyscallError("sched_getaffinity", err)
		}

		cpus := make([]int, 0, mask.Count())
		for cpu := range capacity {
			if mask.IsSet(cpu) {
				cpus = append(cpus, cpu)
			}
		}
		return CPUSet{cpus: cpus}, nil
	}
}

func setAffinity(thread ThreadID, set CPUSet) error {
	var capacity int
	if count := set.Count(); count > 0 {
		capacity = set.cpus[count-1] + 1
	}
	mask := unix.NewCPUSet(capacity)
	for _, cpu := range set.cpus {
		mask.Set(cpu)
	}
	return os.NewSyscallError("sched_setaffinity", unix.SchedSetaffinityDynamic(int(thread), mask))
}
