//go:build linux

package cgroup

import (
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ParseHugeTLBNUMAStat decodes the unsigned key=value byte counters from one
// hugetlb numa_stat record. The total key is required. Invalid input matches
// os.ErrInvalid and returns no partial result. Unknown keys are preserved.
func ParseHugeTLBNUMAStat(data []byte) (map[string]uint64, error) {
	line := strings.TrimSpace(string(data))
	if strings.ContainsRune(line, '\n') {
		return nil, os.ErrInvalid
	}

	counters := make(map[string]uint64)
	for field := range strings.FieldsSeq(line) {
		key, value, found := strings.Cut(field, "=")
		_, duplicate := counters[key]
		if !found || key == "" || duplicate {
			return nil, os.ErrInvalid
		}

		count, err := decimal(value)
		if err != nil {
			return nil, err
		}

		counters[key] = count
	}
	if _, ok := counters["total"]; !ok {
		return nil, os.ErrInvalid
	}
	return counters, nil
}

// HugePageSize identifies a HugeTLB page size in bytes. Valid sizes are powers
// of two of at least 1 KiB. HugeTLBPageSizes lists the sizes exposed by a group.
type HugePageSize uint64

// HugePageCharge selects the HugeTLB accounting used in an operation.
type HugePageCharge uint8

// HugePageFault selects faulted pages, including for the zero value.
const HugePageFault HugePageCharge = 0

// HugePageReservation selects reservation accounting, which can charge a
// mapping before its pages are faulted.
const HugePageReservation HugePageCharge = 1

// HugeTLBPageSizes lists the page sizes with HugeTLB controls in this group, in
// ascending byte order. An empty result means the files are absent, as on the
// hierarchy root or when the controller is disabled. The sizes can change
// with controller delegation. They imply neither free pages in the system
// pool nor permission to write limits.
func (g *Group) HugeTLBPageSizes() ([]HugePageSize, error) {
	// Open a fresh directory stream so concurrent calls have independent offsets.
	dir, err := g.openFile(".", unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	var sizes []HugePageSize
	// A delegated group can have many children. Retain only the matching sizes.
	const batchSize = 32
	for {
		entries, err := dir.ReadDir(batchSize)
		if err != nil && err != io.EOF {
			return nil, err
		}

		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				continue
			}

			if size, ok := hugePageSizeFromCurrentFile(entry.Name()); ok {
				sizes = append(sizes, size)
			}
		}
		if err == io.EOF {
			break
		}
	}
	slices.Sort(sizes)
	return sizes, nil
}

// HugeTLBMax reads the byte limit for size and charge. Max denotes an
// unlimited setting at this level. An absent control file matches os.ErrNotExist.
func (g *Group) HugeTLBMax(size HugePageSize, charge HugePageCharge) (Limit, error) {
	name, err := hugeTLBFile(size, charge, "max")
	if err != nil {
		return 0, err
	}

	return g.limit(name)
}

// SetHugeTLBMax writes the byte limit for size and charge. Linux rounds a
// finite limit down to a whole huge page and may refuse to reduce a limit below
// current usage. Max removes the local limit. Ancestor limits and the system's
// pool still apply. The caller needs write permission on the selected file.
func (g *Group) SetHugeTLBMax(size HugePageSize, charge HugePageCharge, limit Limit) error {
	name, err := hugeTLBFile(size, charge, "max")
	if err != nil {
		return err
	}

	return g.setLimit(name, limit)
}

// HugeTLBCurrent reads bytes charged for size and charge across this group's
// subtree. Fault and reservation usage are independent and can overlap.
func (g *Group) HugeTLBCurrent(size HugePageSize, charge HugePageCharge) (uint64, error) {
	name, err := hugeTLBFile(size, charge, "current")
	if err != nil {
		return 0, err
	}

	return g.number(name)
}

// HugeTLBEvents reads limit events for size across this group's subtree. The
// max counter includes both fault and reservation refusals and is attributed
// to the group attempting a charge. Unknown counters are preserved.
func (g *Group) HugeTLBEvents(size HugePageSize) (map[string]uint64, error) {
	name, err := hugeTLBFile(size, HugePageFault, "events")
	if err != nil {
		return nil, err
	}

	return g.counters(name)
}

// HugeTLBEventsLocal reads the same counters as HugeTLBEvents for attempts
// originating in this group alone.
func (g *Group) HugeTLBEventsLocal(size HugePageSize) (map[string]uint64, error) {
	name, err := hugeTLBFile(size, HugePageFault, "events.local")
	if err != nil {
		return nil, err
	}

	return g.counters(name)
}

// HugeTLBNUMAStat reads the total and per-node faulted bytes for size across
// the subtree. Independently sampled counters can differ during concurrent
// accounting. Unknown numeric fields are preserved.
func (g *Group) HugeTLBNUMAStat(size HugePageSize) (map[string]uint64, error) {
	name, err := hugeTLBFile(size, HugePageFault, "numa_stat")
	if err != nil {
		return nil, err
	}

	data, err := g.read(name)
	if err != nil {
		return nil, err
	}

	return ParseHugeTLBNUMAStat(data)
}

func hugeTLBFile(size HugePageSize, charge HugePageCharge, suffix string) (string, error) {
	if size < 1<<10 || size&(size-1) != 0 {
		return "", os.ErrInvalid
	}

	switch charge {
	case HugePageFault:
	case HugePageReservation:
		suffix = "rsvd." + suffix
	default:
		return "", os.ErrInvalid
	}

	// Linux spells page sizes with binary KB, MB, or GB units in file names.
	var label string
	switch {
	case size >= 1<<30:
		label = strconv.FormatUint(uint64(size)>>30, 10) + "GB"
	case size >= 1<<20:
		label = strconv.FormatUint(uint64(size)>>20, 10) + "MB"
	default:
		label = strconv.FormatUint(uint64(size)>>10, 10) + "KB"
	}
	return "hugetlb." + label + "." + suffix, nil
}

func hugePageSizeFromCurrentFile(name string) (HugePageSize, bool) {
	label, prefixed := strings.CutPrefix(name, "hugetlb.")
	label, suffixed := strings.CutSuffix(label, ".current")
	if !prefixed || !suffixed || len(label) < 3 {
		return 0, false
	}

	number, unit := label[:len(label)-2], label[len(label)-2:]
	var multiplier uint64
	switch unit {
	case "GB":
		multiplier = 1 << 30
	case "MB":
		multiplier = 1 << 20
	case "KB":
		multiplier = 1 << 10
	default:
		return 0, false
	}
	value, err := decimal(number)
	if err != nil {
		return 0, false
	}
	if value > math.MaxUint64/multiplier {
		return 0, false
	}

	return HugePageSize(value * multiplier), true
}
