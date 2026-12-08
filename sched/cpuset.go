//go:build linux

package sched

import (
	"os"
	"slices"
)

const (
	// Leave room for larger kernels while bounding native mask allocation.
	maxCPUs = 1 << 16
)

// NewCPUSet constructs a set from zero-based logical CPU IDs. Repeated IDs
// count once. IDs outside 0 through 65535 match [os.ErrInvalid].
// Linux determines which IDs are available when affinity is set.
func NewCPUSet(cpus ...int) (CPUSet, error) {
	for _, cpu := range cpus {
		if cpu < 0 || cpu >= maxCPUs {
			return CPUSet{}, os.ErrInvalid
		}
	}

	ids := slices.Clone(cpus)
	slices.Sort(ids)
	return CPUSet{cpus: slices.Compact(ids)}, nil
}

// CPUSet is an immutable set of logical CPU IDs. Its zero value is empty.
// Copies can be shared across goroutines.
type CPUSet struct {
	cpus []int
}

// CPUs returns an independent copy of the CPU IDs in ascending order.
func (set CPUSet) CPUs() []int {
	return slices.Clone(set.cpus)
}

// Count returns the number of CPUs in the set.
func (set CPUSet) Count() int {
	return len(set.cpus)
}

// Contains reports whether the set includes cpu.
func (set CPUSet) Contains(cpu int) bool {
	_, found := slices.BinarySearch(set.cpus, cpu)
	return found
}
