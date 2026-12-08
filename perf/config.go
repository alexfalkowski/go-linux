//go:build linux

package perf

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// CurrentThread selects the OS thread that opens the performance event. A Go
// goroutine measuring its own work should lock to that thread before opening
// the resource and stay locked until the measurement finishes.
func CurrentThread() Target {
	return Target{}
}

// Thread selects a numeric Linux thread ID in the caller's PID namespace.
// Zero selects the calling OS thread. Coordinate with the thread owner when
// opening an event to avoid ID reuse. A thread-group ID selects only its leader.
func Thread(id int) Target {
	return Target{thread: id}
}

// CPU selects all threads on the given logical CPU. Linux applies separate
// access restrictions to measurements on a whole CPU.
func CPU(cpu int) Target {
	return Target{cpu: cpu, scope: targetCPU}
}

// Target identifies a Linux thread, optionally restricted to a CPU, or all
// threads on a selected CPU. The zero value selects the calling OS thread.
type Target struct {
	thread int
	cpu    int
	scope  targetScope
}

// OnCPU restricts the target to the given logical CPU. For a whole-CPU
// target, it replaces the previously selected CPU.
func (target Target) OnCPU(cpu int) Target {
	if target.scope == targetCPU {
		return CPU(cpu)
	}

	return Target{thread: target.thread, cpu: cpu, scope: targetThreadCPU}
}

func (target Target) coordinates() (int, int, error) {
	invalidThread := target.thread < 0 || target.thread > math.MaxInt32
	invalidCPU := target.cpu < 0 || target.cpu > math.MaxInt32
	if invalidThread || invalidCPU {
		return 0, 0, os.ErrInvalid
	}

	switch target.scope {
	case targetCPU:
		return -1, target.cpu, nil
	case targetThreadCPU:
		return target.thread, target.cpu, nil
	default:
		return target.thread, -1, nil
	}
}

type targetScope uint8

const (
	targetThread targetScope = iota
	targetThreadCPU
	targetCPU
)

// SoftwareEvent identifies a Linux PERF_COUNT_SW event.
type SoftwareEvent uint64

// CPUClock counts a high-resolution CPU clock in nanoseconds.
const CPUClock SoftwareEvent = unix.PERF_COUNT_SW_CPU_CLOCK

// TaskClock counts task CPU time in nanoseconds.
const TaskClock SoftwareEvent = unix.PERF_COUNT_SW_TASK_CLOCK

// PageFaults counts major and minor page faults.
const PageFaults SoftwareEvent = unix.PERF_COUNT_SW_PAGE_FAULTS

// ContextSwitches counts context switches.
const ContextSwitches SoftwareEvent = unix.PERF_COUNT_SW_CONTEXT_SWITCHES

// CPUMigrations counts thread migrations between CPUs.
const CPUMigrations SoftwareEvent = unix.PERF_COUNT_SW_CPU_MIGRATIONS

// MinorPageFaults counts faults satisfied without storage I/O.
const MinorPageFaults SoftwareEvent = unix.PERF_COUNT_SW_PAGE_FAULTS_MIN

// MajorPageFaults counts faults that required storage I/O.
const MajorPageFaults SoftwareEvent = unix.PERF_COUNT_SW_PAGE_FAULTS_MAJ

// HardwareEvent identifies a Linux PERF_COUNT_HW event. Support depends on
// the PMU exposed to the running kernel.
type HardwareEvent uint64

// CPUCycles counts CPU cycles, subject to frequency changes.
const CPUCycles HardwareEvent = unix.PERF_COUNT_HW_CPU_CYCLES

// Instructions counts retired instructions.
const Instructions HardwareEvent = unix.PERF_COUNT_HW_INSTRUCTIONS

// CacheReferences counts cache references as defined by the hardware.
const CacheReferences HardwareEvent = unix.PERF_COUNT_HW_CACHE_REFERENCES

// CacheMisses counts cache misses as defined by the hardware.
const CacheMisses HardwareEvent = unix.PERF_COUNT_HW_CACHE_MISSES

// BranchInstructions counts retired branch instructions.
const BranchInstructions HardwareEvent = unix.PERF_COUNT_HW_BRANCH_INSTRUCTIONS

// BranchMisses counts mispredicted branch instructions.
const BranchMisses HardwareEvent = unix.PERF_COUNT_HW_BRANCH_MISSES

// BusCycles counts bus cycles as defined by the hardware.
const BusCycles HardwareEvent = unix.PERF_COUNT_HW_BUS_CYCLES

// StalledCyclesFrontend counts frontend stall cycles.
const StalledCyclesFrontend HardwareEvent = unix.PERF_COUNT_HW_STALLED_CYCLES_FRONTEND

// StalledCyclesBackend counts backend stall cycles.
const StalledCyclesBackend HardwareEvent = unix.PERF_COUNT_HW_STALLED_CYCLES_BACKEND

// ReferenceCPUCycles counts CPU cycles unaffected by frequency scaling.
const ReferenceCPUCycles HardwareEvent = unix.PERF_COUNT_HW_REF_CPU_CYCLES

type eventKind uint8

const (
	eventSoftware eventKind = iota + 1
	eventHardware
	eventRaw
)

// Software selects an event from Linux's software PMU. Numeric event codes
// beyond the named constants are passed to Linux for validation.
func Software(event SoftwareEvent) Event {
	return Event{kind: eventSoftware, config: uint64(event)}
}

// Hardware selects a generic hardware event that Linux maps to the PMU.
func Hardware(event HardwareEvent) Event {
	return Event{kind: eventHardware, config: uint64(event)}
}

// Raw selects PERF_TYPE_RAW with a PMU-specific config word. Its encoding
// depends on the processor and must come from the PMU's documentation.
func Raw(config uint64) Event {
	return Event{kind: eventRaw, config: config}
}

// Event selects the kind and configuration of a performance counter. Use
// [Software], [Hardware], or [Raw] to construct one. The zero value is invalid.
type Event struct {
	config uint64
	kind   eventKind
}

// Flags requests accounting domains and scheduling behavior for an event.
// Domain filtering depends on the event. [CPUClock] and [TaskClock] include
// time spent in both user and kernel mode.
// Zero permits all domains, allows multiplexing, and leaves inheritance off.
type Flags uint64

// ExcludeUser requests exclusion of events in userspace.
const ExcludeUser Flags = unix.PerfBitExcludeUser

// ExcludeKernel requests exclusion of events in kernel mode.
const ExcludeKernel Flags = unix.PerfBitExcludeKernel

// ExcludeHypervisor requests exclusion of events in the hypervisor.
const ExcludeHypervisor Flags = unix.PerfBitExcludeHv

// Inherit includes events from new descendant tasks of the measured thread.
const Inherit Flags = unix.PerfBitInherit

// Pinned asks Linux to keep a hardware event scheduled while enabled.
// Use it on a standalone event or group leader.
const Pinned Flags = unix.PerfBitPinned

// Exclusive asks that a group or standalone event be the only group on its PMU.
// Use it on a standalone event or group leader.
const Exclusive Flags = unix.PerfBitExclusive

// Config specifies which event to count and its accounting and scheduling flags.
type Config struct {
	// Event is the software, generic hardware, or raw PMU event to count.
	Event Event

	// Flags selects exclusions, inheritance, or scheduling requirements.
	Flags Flags
}

func (config Config) attributes() (unix.PerfEventAttr, error) {
	const supported = ExcludeUser | ExcludeKernel | ExcludeHypervisor | Inherit | Pinned | Exclusive
	if config.Flags&^supported != 0 {
		return unix.PerfEventAttr{}, os.ErrInvalid
	}

	var kind uint32
	switch config.Event.kind {
	case eventSoftware:
		kind = unix.PERF_TYPE_SOFTWARE
	case eventHardware:
		kind = unix.PERF_TYPE_HARDWARE
	case eventRaw:
		kind = unix.PERF_TYPE_RAW
	default:
		return unix.PerfEventAttr{}, os.ErrInvalid
	}

	return unix.PerfEventAttr{
		Type:        kind,
		Config:      config.Event.config,
		Read_format: unix.PERF_FORMAT_TOTAL_TIME_ENABLED | unix.PERF_FORMAT_TOTAL_TIME_RUNNING | unix.PERF_FORMAT_ID,
		Bits:        uint64(config.Flags),
	}, nil
}
