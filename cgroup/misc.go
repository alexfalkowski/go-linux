//go:build linux

package cgroup

import (
	"math"
	"os"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/sys/unix"
)

// ParseMiscCounters decodes misc.capacity, misc.current, or misc.peak. It keeps
// all resource names and accepts empty snapshots. Duplicate keys, malformed
// records, and nondecimal or overflowing counts match os.ErrInvalid and return
// no partial snapshot.
func ParseMiscCounters(data []byte) (map[MiscResource]uint64, error) {
	return parseFlatRecords[MiscResource](data, decimal)
}

// ParseMiscMax decodes misc.max, preserving all resource names. It accepts an
// empty snapshot and reads "max" as MiscUnlimited. Duplicate keys, malformed
// records, and invalid quantities match os.ErrInvalid with no partial result.
func ParseMiscMax(data []byte) (map[MiscResource]MiscLimit, error) {
	return parseFlatRecords[MiscResource](data, func(value string) (MiscLimit, error) {
		if value == "max" {
			return MiscUnlimited, nil
		}

		count, err := decimal(value)
		if err != nil {
			return 0, err
		}

		return MiscLimit(count), nil
	})
}

// ParseMiscEvents decodes misc.events or misc.events.local. It preserves full
// keys such as "sev.max", accepts empty snapshots, and applies the record and
// counter validation of ParseMiscCounters.
func ParseMiscEvents(data []byte) (map[string]uint64, error) {
	return parseFlatRecords[string](data, decimal)
}

// MiscResource identifies a miscellaneous scalar resource by its Linux name.
// Snapshots preserve names added by the kernel.
type MiscResource string

// MiscSEV counts AMD SEV address space identifiers.
const MiscSEV MiscResource = "sev"

// MiscSEVES counts address space identifiers in the AMD SEV-ES pool.
const MiscSEVES MiscResource = "sev_es"

// MiscTDX counts Intel TDX hardware key identifiers.
const MiscTDX MiscResource = "tdx"

// MiscLimit is a finite unsigned resource count or MiscUnlimited.
// Zero denies new charges. Linux reserves the largest uint64 for "max".
type MiscLimit uint64

// MiscUnlimited removes the local cap on a miscellaneous resource. Ancestor
// limits and platform capacity still apply.
const MiscUnlimited MiscLimit = math.MaxUint64

// MiscCapacity reads the platform resource counts from misc.capacity. Linux
// exposes this file at the hierarchy root. A missing file matches os.ErrNotExist.
// An empty snapshot means that no resources have registered positive capacity.
func (g *Group) MiscCapacity() (map[MiscResource]uint64, error) {
	return g.miscCounters("misc.capacity")
}

// MiscCurrent reads resource charges in this group and its descendants.
// A charge stays with the group where it was made until the resource is freed,
// including after a process migrates. Absent resources have no record.
func (g *Group) MiscCurrent() (map[MiscResource]uint64, error) {
	return g.miscCounters("misc.current")
}

// MiscPeak reads the kernel's lifetime usage watermark for each resource in
// this group and its descendants. Absent resources have no record.
func (g *Group) MiscPeak() (map[MiscResource]uint64, error) {
	return g.miscCounters("misc.peak")
}

// MiscMax reads local limits for resources with registered positive capacity.
// Linux exposes misc.max on non-root groups with the controller enabled.
func (g *Group) MiscMax() (map[MiscResource]MiscLimit, error) {
	data, err := g.read("misc.max")
	if err != nil {
		return nil, err
	}

	return ParseMiscMax(data)
}

// SetMiscMax writes a local cap for one resource. The change affects new
// charges. Linux accepts caps greater than platform capacity and continues to
// enforce ancestor limits and capacity. Malformed names match os.ErrInvalid.
// Other names outside the supported resource vocabulary match EOPNOTSUPP.
// Linux returns EINVAL for a named resource without registered capacity,
// and file availability and permission errors retain their errno.
func (g *Group) SetMiscMax(resource MiscResource, limit MiscLimit) error {
	const name = "misc.max"
	key := string(resource)
	invalidToken := strings.ContainsFunc(key, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	if !validName(key) || invalidToken {
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}

	switch resource {
	case MiscSEV, MiscSEVES, MiscTDX:
	default:
		return &os.PathError{Op: "write", Path: name, Err: unix.EOPNOTSUPP}
	}

	var value string
	if limit == MiscUnlimited {
		value = "max"
	} else {
		value = strconv.FormatUint(uint64(limit), 10)
	}
	return g.write(name, []byte(key+" "+value))
}

// MiscEvents reads hierarchical misc.events counters, preserving kernel keys
// such as "sev.max". A max event is attributed to the group where the charge
// was refused and is visible in its ancestors with this file.
func (g *Group) MiscEvents() (map[string]uint64, error) {
	return g.miscEvents("misc.events")
}

// MiscEventsLocal reads misc.events.local counters, preserving kernel keys.
// A max event counts refusals at this group, including charges attempted by
// descendants that reached this group's limit.
func (g *Group) MiscEventsLocal() (map[string]uint64, error) {
	return g.miscEvents("misc.events.local")
}

func (g *Group) miscCounters(name string) (map[MiscResource]uint64, error) {
	data, err := g.read(name)
	if err != nil {
		return nil, err
	}

	return ParseMiscCounters(data)
}

func (g *Group) miscEvents(name string) (map[string]uint64, error) {
	data, err := g.read(name)
	if err != nil {
		return nil, err
	}

	return ParseMiscEvents(data)
}
