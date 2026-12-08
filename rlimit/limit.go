//go:build linux

package rlimit

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// Unlimited is the exact Linux prlimit64 representation of infinity.
const Unlimited uint64 = unix.RLIM_INFINITY

// Get reads the current process's limits for resource. Linux reports EINVAL
// for an unrecognized resource.
func Get(resource Resource) (Limits, error) {
	return get(0, resource)
}

// Swap changes the current process's limits and returns their previous
// values from the same kernel operation. Linux reports EINVAL when Soft
// exceeds Hard and EPERM when an unprivileged caller tries to raise Hard.
// A successful [OpenFiles] change also follows Go's explicit-update
// behavior for file descriptor limits inherited by future exec children.
func Swap(resource Resource, limits Limits) (Limits, error) {
	return swap(0, resource, limits)
}

// Limits contains the soft and hard values in the selected resource's units.
// The zero value sets both values to zero.
type Limits struct {
	// Soft is the value Linux uses for enforcement. It can be [Unlimited]
	// when Hard is also unlimited.
	Soft uint64

	// Hard is the ceiling for Soft. Raising Hard requires CAP_SYS_RESOURCE in
	// the initial user namespace and remains subject to resource-specific ceilings.
	Hard uint64
}

// ProcessID is a numeric process ID in the caller's PID namespace. Methods
// require a positive ID representable as a signed 32-bit Linux pid_t.
// Coordinate with the target's owner to prevent PID reuse during an operation.
type ProcessID int

// Get reads the target process's limits for resource. An invalid ID matches
// [os.ErrInvalid]. Linux may report ESRCH for a missing target or EPERM for
// insufficient authority.
func (process ProcessID) Get(resource Resource) (Limits, error) {
	if !process.valid() {
		return Limits{}, os.NewSyscallError("prlimit64", os.ErrInvalid)
	}

	return get(process, resource)
}

// Swap changes the target process's limits and atomically returns the
// previous values. The same limit rules as [Swap] and target checks as
// [ProcessID.Get] apply.
func (process ProcessID) Swap(resource Resource, limits Limits) (Limits, error) {
	if !process.valid() {
		return Limits{}, os.NewSyscallError("prlimit64", os.ErrInvalid)
	}

	return swap(process, resource, limits)
}

func (process ProcessID) valid() bool {
	return process > 0 && process <= math.MaxInt32
}

func get(process ProcessID, resource Resource) (Limits, error) {
	var current unix.Rlimit
	if err := unix.Prlimit(int(process), int(resource), nil, &current); err != nil {
		return Limits{}, os.NewSyscallError("prlimit64", err)
	}

	return Limits{Soft: current.Cur, Hard: current.Max}, nil
}

func swap(process ProcessID, resource Resource, limits Limits) (Limits, error) {
	next := unix.Rlimit{Cur: limits.Soft, Max: limits.Hard}
	var previous unix.Rlimit
	if err := unix.Prlimit(int(process), int(resource), &next, &previous); err != nil {
		return Limits{}, os.NewSyscallError("prlimit64", err)
	}

	return Limits{Soft: previous.Cur, Hard: previous.Max}, nil
}
