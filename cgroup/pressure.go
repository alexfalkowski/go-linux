//go:build linux

package cgroup

import (
	"os"
	"strings"
)

// ParsePressure parses a pressure file into a map keyed by stall class.
// Linux uses "some" when at least one task is stalled and "full" when all
// non-idle tasks are stalled. Classes and fields can arrive in any order.
// An omitted class remains absent. Additional classes with the native
// average and total fields are retained. An empty or malformed snapshot,
// including duplicate classes or fields, matches os.ErrInvalid.
func ParsePressure(data []byte) (map[string]PressureStall, error) {
	values := make(map[string]PressureStall)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}

		class := fields[0]
		if _, exists := values[class]; exists {
			return nil, os.ErrInvalid
		}

		value, err := parsePressureStall(fields[1:])
		if err != nil {
			return nil, err
		}

		values[class] = value
	}
	if len(values) == 0 {
		return nil, os.ErrInvalid
	}
	return values, nil
}

// PressureStall holds one row of Linux pressure stall information (PSI).
type PressureStall struct {
	// Other retains unrecognized key-value fields with their native text values.
	Other map[string]string
	// Avg10 is the stall percentage over the kernel's 10-second trend window.
	Avg10 float64
	// Avg60 is the stall percentage over the kernel's 60-second trend window.
	Avg60 float64
	// Avg300 is the stall percentage over the kernel's 300-second trend window.
	Avg300 float64
	// TotalMicroseconds is the cumulative stall time in microseconds.
	TotalMicroseconds uint64
}

// CPUPressure reads the group's cpu.pressure snapshot. The kernel file
// accounts for the subtree and requires pressure stall information support.
func (g *Group) CPUPressure() (map[string]PressureStall, error) {
	return g.pressure("cpu.pressure")
}

// MemoryPressure reads the group's memory.pressure snapshot, including
// descendants. The averages and total reflect the kernel's observed stalls.
func (g *Group) MemoryPressure() (map[string]PressureStall, error) {
	return g.pressure("memory.pressure")
}

// IOPressure reads the group's io.pressure snapshot, including descendants.
// The snapshot has no per-device attribution.
func (g *Group) IOPressure() (map[string]PressureStall, error) {
	return g.pressure("io.pressure")
}

// IRQPressure reads the group's irq.pressure snapshot, including descendants.
// Linux 7.0 reports only the full row. Availability requires kernel IRQ-time
// accounting support as well as PSI.
func (g *Group) IRQPressure() (map[string]PressureStall, error) {
	return g.pressure("irq.pressure")
}

func (g *Group) pressure(name string) (map[string]PressureStall, error) {
	data, err := g.read(name)
	if err != nil {
		return nil, err
	}

	return ParsePressure(data)
}

func parsePressureStall(fields []string) (PressureStall, error) {
	values := make(map[string]string, len(fields))
	for _, field := range fields {
		key, value, found := strings.Cut(field, "=")
		emptyField := key == "" || value == ""
		if !found || emptyField {
			return PressureStall{}, os.ErrInvalid
		}
		if _, exists := values[key]; exists {
			return PressureStall{}, os.ErrInvalid
		}

		values[key] = value
	}

	avg10, err := percentage(values["avg10"])
	if err != nil {
		return PressureStall{}, err
	}

	avg60, err := percentage(values["avg60"])
	if err != nil {
		return PressureStall{}, err
	}

	avg300, err := percentage(values["avg300"])
	if err != nil {
		return PressureStall{}, err
	}

	total, err := decimal(values["total"])
	if err != nil {
		return PressureStall{}, err
	}

	delete(values, "avg10")
	delete(values, "avg60")
	delete(values, "avg300")
	delete(values, "total")
	return PressureStall{
		Avg10: float64(avg10) / 100, Avg60: float64(avg60) / 100,
		Avg300: float64(avg300) / 100, TotalMicroseconds: total, Other: values,
	}, nil
}
