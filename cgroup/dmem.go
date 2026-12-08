//go:build linux

package cgroup

import (
	"io/fs"
	"os"
	"strings"
	"unicode"
)

// ParseDmemCapacity decodes dmem.capacity, retaining all region keys and the
// full unsigned byte counts. It accepts an empty snapshot. Malformed and
// duplicate records match os.ErrInvalid and return no partial result.
func ParseDmemCapacity(data []byte) (map[DmemRegion]uint64, error) {
	return parseFlatRecords[DmemRegion](data, decimal)
}

// ParseDmemValues decodes dmem.current, dmem.peak, dmem.max, dmem.min, or
// dmem.low. It retains every region key and the native "max" marker. It
// applies the same record validation as ParseDmemCapacity.
func ParseDmemValues(data []byte) (map[DmemRegion]Limit, error) {
	return parseFlatRecords[DmemRegion](data, func(text string) (Limit, error) {
		var value Limit
		err := value.UnmarshalText([]byte(text))
		return value, err
	})
}

// DmemRegion is a driver-registered device-memory key, such as
// "drm/0000:03:00.0/vram0". Its slashes are part of the key. A key can be
// reused from a snapshot while its region remains registered.
type DmemRegion string

// DmemCapacity reads region capacities in bytes at the real hierarchy root.
// Drivers can reserve part of a region for internal use. A missing control
// file matches os.ErrNotExist. An empty map means no regions were reported.
func (g *Group) DmemCapacity() (map[DmemRegion]uint64, error) {
	data, err := g.read("dmem.capacity")
	if err != nil {
		return nil, err
	}

	return ParseDmemCapacity(data)
}

// DmemCurrent reads bytes charged to the group and its descendants. A charge
// stays with its allocating group until the driver releases it, including
// after process migration. Max denotes a saturated kernel counter. Check map
// membership to distinguish an unreported region from a zero count.
func (g *Group) DmemCurrent() (map[DmemRegion]Limit, error) {
	return g.dmemValues("dmem.current")
}

// DmemPeak reads lifetime peak usage in bytes for the group and its descendants.
// Max denotes a saturated kernel counter. A missing dmem.peak file, including
// on Linux 7.0, matches os.ErrNotExist.
func (g *Group) DmemPeak() (map[DmemRegion]Limit, error) {
	return g.dmemValues("dmem.peak")
}

// DmemMax reads the local hard cap in bytes for each reported region. Max
// removes the local cap. Ancestor limits continue to apply.
func (g *Group) DmemMax() (map[DmemRegion]Limit, error) {
	return g.dmemValues("dmem.max")
}

// SetDmemMax submits a hard cap in bytes for one region. Zero requests that
// new charges be refused and Max clears the local cap. The write is nonblocking
// with respect to reclaim. Read DmemMax to confirm the configured value. Linux
// 7.0 can leave the previous limit in effect when the request is below usage.
// Malformed keys and values match os.ErrInvalid. Linux 7.0 returns EINVAL for
// an unregistered key. Missing files and permission errors retain their errno.
func (g *Group) SetDmemMax(region DmemRegion, limit Limit) error {
	return g.setDmemValue("dmem.max", region, limit)
}

// DmemMin reads the configured hard eviction protection in bytes per region.
// Effective protection depends on the hierarchy, usage, and driver support.
func (g *Group) DmemMin() (map[DmemRegion]Limit, error) {
	return g.dmemValues("dmem.min")
}

// SetDmemMin submits hard eviction protection for one region. Zero clears
// local protection and Max requests the kernel's maximum. See SetDmemMax for
// key validation and file errors.
func (g *Group) SetDmemMin(region DmemRegion, limit Limit) error {
	return g.setDmemValue("dmem.min", region, limit)
}

// DmemLow reads the configured best-effort eviction protection in bytes per region.
// Effective protection depends on the hierarchy, usage, and driver support.
func (g *Group) DmemLow() (map[DmemRegion]Limit, error) {
	return g.dmemValues("dmem.low")
}

// SetDmemLow submits best-effort eviction protection for one region. Zero
// clears local protection and Max requests the kernel's maximum. See
// SetDmemMax for key validation and file errors.
func (g *Group) SetDmemLow(region DmemRegion, limit Limit) error {
	return g.setDmemValue("dmem.low", region, limit)
}

func (g *Group) dmemValues(name string) (map[DmemRegion]Limit, error) {
	data, err := g.read(name)
	if err != nil {
		return nil, err
	}

	return ParseDmemValues(data)
}

func (g *Group) setDmemValue(name string, region DmemRegion, limit Limit) error {
	key := string(region)
	invalidToken := strings.ContainsFunc(key, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	})
	if !fs.ValidPath(key) || key == "." || invalidToken {
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}

	value, err := limit.MarshalText()
	if err != nil {
		return &os.PathError{Op: "write", Path: name, Err: err}
	}

	return g.write(name, []byte(key+" "+string(value)))
}
