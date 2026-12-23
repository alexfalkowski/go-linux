//go:build linux

package cgroup

import (
	"cmp"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// IDRange is an inclusive interval in an IDSet. The zero value represents ID 0.
type IDRange struct {
	// First is the lowest ID in the range.
	First uint32
	// Last is the highest ID in the range, at least First.
	Last uint32
}

// IDSet is a sparse Linux CPU or memory-node list. A nil or empty set
// represents an empty list. Ranges are inclusive and are never expanded.
type IDSet []IDRange

// MarshalText encodes a Linux list such as "0-2,5,9-11". Overlapping and
// adjacent ranges are merged without modifying the caller's slice. A reversed
// range matches os.ErrInvalid.
func (set IDSet) MarshalText() ([]byte, error) {
	ranges, err := normalizeIDs(set)
	if err != nil {
		return nil, err
	}

	var text []byte
	for index, interval := range ranges {
		if index > 0 {
			text = append(text, ',')
		}
		text = strconv.AppendUint(text, uint64(interval.First), 10)
		if interval.Last > interval.First {
			text = append(text, '-')
			text = strconv.AppendUint(text, uint64(interval.Last), 10)
		}
	}
	return text, nil
}

// UnmarshalText decodes a Linux list into ascending disjoint ranges. Blank
// input decodes to nil. Malformed input matches os.ErrInvalid and leaves set
// unchanged. CPU and node availability is checked only by Linux when writing.
func (set *IDSet) UnmarshalText(data []byte) error {
	text := strings.TrimSpace(string(data))
	var ranges IDSet
	if text != "" {
		for field := range strings.SplitSeq(text, ",") {
			first, last, interval := strings.Cut(field, "-")
			start, err := strconv.ParseUint(first, 10, 32)
			if err != nil {
				return os.ErrInvalid
			}

			end := start
			if interval {
				end, err = strconv.ParseUint(last, 10, 32)
				if err != nil {
					return os.ErrInvalid
				}
			}
			// Both endpoints were parsed with 32-bit bounds.
			ranges = append(ranges, IDRange{First: uint32(start), Last: uint32(end)})
		}
	}

	value, err := normalizeIDs(ranges)
	if err != nil {
		return err
	}

	*set = value
	return nil
}

// PartitionMode is a writable cpuset.cpus.partition mode.
type PartitionMode string

// PartitionMember places the group in an enclosing partition.
const PartitionMember PartitionMode = "member"

// PartitionRoot requests the root of a load-balanced CPU partition.
const PartitionRoot PartitionMode = "root"

// PartitionIsolated requests a root without scheduler load balancing.
const PartitionIsolated PartitionMode = "isolated"

// PartitionState is a snapshot of cpuset.cpus.partition.
type PartitionState struct {
	// Mode is the mode reported by Linux, including unrecognized future modes.
	Mode PartitionMode
	// Reason holds Linux's diagnostic when one is available.
	Reason string
	// Invalid reports a degraded partition root.
	Invalid bool
}

// UnmarshalText decodes a cpuset.cpus.partition snapshot. A malformed
// diagnostic matches os.ErrInvalid and leaves state unchanged.
func (state *PartitionState) UnmarshalText(data []byte) error {
	text := strings.TrimSpace(string(data))
	mode, status, hasStatus := strings.Cut(text, " ")
	if mode == "" || strings.IndexFunc(mode, unicode.IsSpace) >= 0 || strings.ContainsRune(mode, 0) {
		return os.ErrInvalid
	}

	value := PartitionState{Mode: PartitionMode(mode), Invalid: hasStatus}
	if hasStatus && status != "invalid" {
		reason, hasPrefix := strings.CutPrefix(status, "invalid (")
		reason, hasSuffix := strings.CutSuffix(reason, ")")
		invalidReason := reason == "" || strings.ContainsAny(reason, "\n\r")
		if !hasPrefix || !hasSuffix || invalidReason {
			return os.ErrInvalid
		}

		value.Reason = reason
	}
	*state = value
	return nil
}

// CPUs returns the configured cpuset.cpus list. An empty list inherits CPUs.
func (g *Group) CPUs() (IDSet, error) {
	return g.ids("cpuset.cpus")
}

// SetCPUs writes cpuset.cpus. An empty list restores inheritance.
func (g *Group) SetCPUs(cpus IDSet) error {
	return g.setIDs("cpuset.cpus", cpus)
}

// EffectiveCPUs returns cpuset.cpus.effective, the online CPUs granted by Linux.
func (g *Group) EffectiveCPUs() (IDSet, error) {
	return g.ids("cpuset.cpus.effective")
}

// MemoryNodes returns the configured cpuset.mems list. An empty list inherits
// memory nodes.
func (g *Group) MemoryNodes() (IDSet, error) {
	return g.ids("cpuset.mems")
}

// SetMemoryNodes writes cpuset.mems. An empty list restores inheritance.
// Setting a nonempty list can migrate pages of tasks already in the group.
func (g *Group) SetMemoryNodes(nodes IDSet) error {
	return g.setIDs("cpuset.mems", nodes)
}

// EffectiveMemoryNodes returns cpuset.mems.effective, the online memory nodes
// granted by Linux.
func (g *Group) EffectiveMemoryNodes() (IDSet, error) {
	return g.ids("cpuset.mems.effective")
}

// ExclusiveCPUs returns the configured cpuset.cpus.exclusive list.
func (g *Group) ExclusiveCPUs() (IDSet, error) {
	return g.ids("cpuset.cpus.exclusive")
}

// SetExclusiveCPUs writes cpuset.cpus.exclusive. An empty list clears the
// explicit request. Linux checks parent eligibility and sibling exclusivity.
func (g *Group) SetExclusiveCPUs(cpus IDSet) error {
	return g.setIDs("cpuset.cpus.exclusive", cpus)
}

// EffectiveExclusiveCPUs returns cpuset.cpus.exclusive.effective, the CPUs
// eligible for exclusive use by this group's partition.
func (g *Group) EffectiveExclusiveCPUs() (IDSet, error) {
	return g.ids("cpuset.cpus.exclusive.effective")
}

// IsolatedCPUs reads cpuset.cpus.isolated at the actual hierarchy root.
// The list includes CPUs in isolated partitions and CPUs isolated at boot
// by the domain flag of isolcpus. Boot-isolated CPUs remain listed after
// their partition is released.
func (g *Group) IsolatedCPUs() (IDSet, error) {
	return g.ids("cpuset.cpus.isolated")
}

// Partition reads cpuset.cpus.partition, including an invalid state and its
// diagnostic when Linux reports one.
func (g *Group) Partition() (PartitionState, error) {
	data, err := g.read("cpuset.cpus.partition")
	if err != nil {
		return PartitionState{}, err
	}

	var state PartitionState
	err = state.UnmarshalText(data)
	return state, err
}

// SetPartition requests a cpuset partition mode. The parent owns this control
// and Linux does not delegate it. A successful write can yield an invalid
// partition. Read Partition to observe the result.
func (g *Group) SetPartition(mode PartitionMode) error {
	const name = "cpuset.cpus.partition"
	switch mode {
	case PartitionMember, PartitionRoot, PartitionIsolated:
		return g.write(name, []byte(mode))
	default:
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}
}

func (g *Group) ids(name string) (IDSet, error) {
	data, err := g.read(name)
	if err != nil {
		return nil, err
	}

	var ids IDSet
	err = ids.UnmarshalText(data)
	return ids, err
}

func (g *Group) setIDs(name string, ids IDSet) error {
	data, err := ids.MarshalText()
	if err != nil {
		return &os.PathError{Op: "write", Path: name, Err: err}
	}

	// Kernfs will not dispatch a zero-byte write. A newline clears the list.
	return g.write(name, append(data, '\n'))
}

func normalizeIDs(set IDSet) (IDSet, error) {
	if len(set) == 0 {
		return nil, nil
	}

	ranges := slices.Clone(set)
	slices.SortFunc(ranges, func(first, second IDRange) int {
		return cmp.Compare(first.First, second.First)
	})

	merged := ranges[:0]
	for _, interval := range ranges {
		if interval.Last < interval.First {
			return nil, os.ErrInvalid
		}
		if len(merged) > 0 {
			tail := &merged[len(merged)-1]
			if uint64(interval.First) <= uint64(tail.Last)+1 {
				tail.Last = max(tail.Last, interval.Last)
				continue
			}
		}
		merged = append(merged, interval)
	}
	return merged, nil
}
