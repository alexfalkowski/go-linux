//go:build linux

package cgroup

import (
	"errors"
	"io"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// ReclaimSwappiness selects how ReclaimMemory weighs anonymous and file pages.
// Numeric values from 0 through 200 follow Linux's swappiness scale. Zero
// requests file-cache reclaim. Use ReclaimDefaultSwappiness for kernel policy.
type ReclaimSwappiness int16

// ReclaimDefaultSwappiness leaves the swappiness override out of the request.
const ReclaimDefaultSwappiness ReclaimSwappiness = -1

// ReclaimAnonOnly requests anonymous-only reclaim through swappiness=max.
// Affected Linux 7.0 kernels can evict file pages when anonymous pages cannot
// be reclaimed, including when swap is disabled.
const ReclaimAnonOnly ReclaimSwappiness = -2

// MemoryMin reads the configured hard reclaim protection in bytes, or Max.
func (g *Group) MemoryMin() (Limit, error) {
	return g.limit("memory.min")
}

// SetMemoryMin configures hard reclaim protection. Zero clears it and Max
// requests protection for all usage. Linux rounds down to whole pages.
// Effective protection depends on the reclaim target and ancestor settings.
func (g *Group) SetMemoryMin(value Limit) error {
	return g.setLimit("memory.min", value)
}

// MemoryLow reads the configured best-effort reclaim protection in bytes, or Max.
func (g *Group) MemoryLow() (Limit, error) {
	return g.limit("memory.low")
}

// SetMemoryLow configures best-effort reclaim protection. Zero clears it and
// Max requests protection for all usage. Linux rounds down to whole pages.
// Effective protection depends on the reclaim target and ancestor settings.
func (g *Group) SetMemoryLow(value Limit) error {
	return g.setLimit("memory.low", value)
}

// MemoryPeak reads the lifetime peak memory usage in bytes, including descendants.
func (g *Group) MemoryPeak() (uint64, error) {
	return g.number("memory.peak")
}

// MemoryStat reads hierarchical memory.stat values in native units. Memory
// amounts are in bytes. Unknown keys are preserved and missing keys stay absent.
func (g *Group) MemoryStat() (map[string]uint64, error) {
	return g.counters("memory.stat")
}

// MemoryEventsLocal reads local memory.events.local counters. Descendant
// events are excluded. Use MemoryEvents for the scope selected by the mount.
func (g *Group) MemoryEventsLocal() (map[string]uint64, error) {
	return g.counters("memory.events.local")
}

// MemorySwapCurrent reads the current swap usage in bytes, including descendants.
func (g *Group) MemorySwapCurrent() (uint64, error) {
	return g.number("memory.swap.current")
}

// MemorySwapPeak reads the lifetime peak swap usage in bytes, including descendants.
func (g *Group) MemorySwapPeak() (uint64, error) {
	return g.number("memory.swap.peak")
}

// MemorySwapHigh reads the swap usage throttling threshold in bytes, or Max.
func (g *Group) MemorySwapHigh() (Limit, error) {
	return g.limit("memory.swap.high")
}

// SetMemorySwapHigh configures the threshold above which Linux throttles new
// allocations. Linux rounds down to whole pages.
func (g *Group) SetMemorySwapHigh(value Limit) error {
	return g.setLimit("memory.swap.high", value)
}

// MemorySwapMax reads the hard swap usage boundary in bytes, or Max.
func (g *Group) MemorySwapMax() (Limit, error) {
	return g.limit("memory.swap.max")
}

// SetMemorySwapMax limits new swap charges. Zero prohibits new swap charges
// and Max removes the boundary at this level. Linux rounds down to whole pages
// and releases existing entries gradually if usage already exceeds the limit.
func (g *Group) SetMemorySwapMax(value Limit) error {
	return g.setLimit("memory.swap.max", value)
}

// MemorySwapEvents reads hierarchical memory.swap.events counters, retaining
// unknown keys. On a memory_localevents mount these counters are local.
func (g *Group) MemorySwapEvents() (map[string]uint64, error) {
	return g.counters("memory.swap.events")
}

// ReclaimMemory requests synchronous proactive reclaim through memory.reclaim.
// Linux rounds bytes down to whole pages. A sub-page request reclaims nothing.
// Linux can reclaim more than requested. EAGAIN means it reclaimed less, and
// an interrupted write can also have made progress. Each call issues a single
// write and returns the kernel error without retrying. Invalid swappiness
// matches os.ErrInvalid before opening the control file.
func (g *Group) ReclaimMemory(bytes uint64, swappiness ReclaimSwappiness) error {
	const name = "memory.reclaim"
	command := strconv.AppendUint(nil, bytes, 10)
	switch swappiness {
	case ReclaimDefaultSwappiness:
	case ReclaimAnonOnly:
		command = append(command, " swappiness=max"...)
	default:
		if swappiness < 0 || swappiness > 200 {
			return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
		}

		command = append(command, " swappiness="...)
		command = strconv.AppendInt(command, int64(swappiness), 10)
	}

	file, err := g.openFile(name, unix.O_WRONLY)
	if err != nil {
		return err
	}

	// os.File.Write may retry EINTR after Linux has already reclaimed pages.
	n, err := unix.Write(int(file.Fd()), command)
	if err != nil {
		return errors.Join(&os.PathError{Op: "write", Path: name, Err: err}, file.Close())
	}
	if n != len(command) {
		return errors.Join(&os.PathError{Op: "write", Path: name, Err: io.ErrShortWrite}, file.Close())
	}

	return file.Close()
}
