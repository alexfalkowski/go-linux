//go:build linux

package cgroup

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// CPUIdleMode selects the group's fair-class scheduling treatment relative to
// its peers. The zero value selects ordinary weighted scheduling.
type CPUIdleMode uint8

// CPUIdleDisabled selects normal group scheduling.
const CPUIdleDisabled CPUIdleMode = 0

// CPUIdleEnabled selects lowest-priority group scheduling while retaining the
// relative priorities of tasks within the group.
const CPUIdleEnabled CPUIdleMode = 1

// CPUUtilization represents a utilization clamp request in hundredths of one
// percent. For example, 1250 requests 12.50% and zero requests 0%.
type CPUUtilization uint16

// CPUUtilizationMax selects the scheduler's maximum capacity (100%). It
// requests no capping for the maximum clamp and full capacity for the minimum.
const CPUUtilizationMax CPUUtilization = 10000

// MarshalText encodes a percentage or the native "max" token. Values above
// CPUUtilizationMax match os.ErrInvalid.
func (u CPUUtilization) MarshalText() ([]byte, error) {
	switch {
	case u > CPUUtilizationMax:
		return nil, os.ErrInvalid
	case u == CPUUtilizationMax:
		return []byte("max"), nil
	default:
		return fmt.Appendf(nil, "%d.%02d", u/100, u%100), nil
	}
}

// UnmarshalText decodes a decimal percentage or "max". It accepts up to two
// decimal places. Invalid input matches os.ErrInvalid and leaves u unchanged.
func (u *CPUUtilization) UnmarshalText(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "max" {
		*u = CPUUtilizationMax
		return nil
	}

	value, err := percentage(text)
	if err != nil {
		return err
	}

	*u = CPUUtilization(value)
	return nil
}

// CPUMaxBurst reads the fair-class cpu.max.burst allowance. Zero disables
// bursting.
func (g *Group) CPUMaxBurst() (time.Duration, error) {
	value, err := g.number("cpu.max.burst")
	if err != nil {
		return 0, err
	}
	if value > uint64(math.MaxInt64/time.Microsecond) {
		return 0, os.ErrInvalid
	}

	return time.Duration(value) * time.Microsecond, nil
}

// SetCPUMaxBurst writes cpu.max.burst as a nonnegative whole number of
// microseconds. Linux checks the allowance against the current quota and
// returns the kernel error if they are incompatible. Zero disables bursting.
func (g *Group) SetCPUMaxBurst(burst time.Duration) error {
	if burst < 0 || burst%time.Microsecond != 0 {
		return &os.PathError{Op: "write", Path: "cpu.max.burst", Err: os.ErrInvalid}
	}

	return g.write("cpu.max.burst", []byte(strconv.FormatInt(burst.Microseconds(), 10)))
}

// CPUWeightNice reads cpu.weight.nice, the nearest nice value for the group's
// weight. It is a coarser view of the same control as CPUWeight.
func (g *Group) CPUWeightNice() (int, error) {
	data, err := g.read("cpu.weight.nice")
	if err != nil {
		return 0, err
	}

	value, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || value < -20 || value > 19 {
		return 0, os.ErrInvalid
	}
	return value, nil
}

// SetCPUWeightNice writes cpu.weight.nice, changing the group's scheduling
// weight on Linux's nice scale from -20 to 19. It is independent of individual
// tasks' nice values. Values outside the scale match os.ErrInvalid.
func (g *Group) SetCPUWeightNice(nice int) error {
	if nice < -20 || nice > 19 {
		return &os.PathError{Op: "write", Path: "cpu.weight.nice", Err: os.ErrInvalid}
	}

	return g.write("cpu.weight.nice", []byte(strconv.Itoa(nice)))
}

// CPUIdle reads the group's cpu.idle setting.
func (g *Group) CPUIdle() (CPUIdleMode, error) {
	value, err := g.number("cpu.idle")
	if err != nil {
		return 0, err
	}
	if value > uint64(CPUIdleEnabled) {
		return 0, os.ErrInvalid
	}

	return CPUIdleMode(value), nil
}

// SetCPUIdle writes cpu.idle. Linux changes the group's scheduling weight
// when switching modes. Unknown modes match os.ErrInvalid.
func (g *Group) SetCPUIdle(mode CPUIdleMode) error {
	if mode > CPUIdleEnabled {
		return &os.PathError{Op: "write", Path: "cpu.idle", Err: os.ErrInvalid}
	}

	return g.write("cpu.idle", []byte(strconv.FormatUint(uint64(mode), 10)))
}

// CPUStatLocal reads cpu.stat.local, preserving unknown counters. Linux 7.0
// reports throttled_usec in microseconds. A present file with no counters
// returns a nil map and nil error, for example without local CFS accounting.
func (g *Group) CPUStatLocal() (map[string]uint64, error) {
	data, err := g.read("cpu.stat.local")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil, nil
	}

	return ParseCounters(data)
}

// CPUUClampMin reads the requested minimum utilization from cpu.uclamp.min.
// Linux can report max when the request rounds to full scheduler capacity.
func (g *Group) CPUUClampMin() (CPUUtilization, error) {
	return g.cpuUtilization("cpu.uclamp.min")
}

// SetCPUUClampMin writes cpu.uclamp.min. Linux caps the effective minimum by
// the effective maximum. The controller may be absent without group uclamp.
func (g *Group) SetCPUUClampMin(value CPUUtilization) error {
	return g.setCPUUtilization("cpu.uclamp.min", value)
}

// CPUUClampMax reads the requested maximum utilization from cpu.uclamp.max.
// Linux can report max when the request rounds to full scheduler capacity.
func (g *Group) CPUUClampMax() (CPUUtilization, error) {
	return g.cpuUtilization("cpu.uclamp.max")
}

// SetCPUUClampMax writes cpu.uclamp.max. CPUUtilizationMax removes the cap at
// this level. Ancestor clamps still apply.
func (g *Group) SetCPUUClampMax(value CPUUtilization) error {
	return g.setCPUUtilization("cpu.uclamp.max", value)
}

func (g *Group) cpuUtilization(name string) (CPUUtilization, error) {
	data, err := g.read(name)
	if err != nil {
		return 0, err
	}

	var value CPUUtilization
	err = value.UnmarshalText(data)
	return value, err
}

func (g *Group) setCPUUtilization(name string, value CPUUtilization) error {
	data, err := value.MarshalText()
	if err != nil {
		return &os.PathError{Op: "write", Path: name, Err: err}
	}

	return g.write(name, data)
}
