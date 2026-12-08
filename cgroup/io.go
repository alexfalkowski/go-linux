//go:build linux

package cgroup

import (
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

// ParseIOMax decodes io.max, retaining the four limits for each listed device.
// An empty file yields an empty map. Invalid records return no partial result
// and match os.ErrInvalid.
func ParseIOMax(data []byte) (map[Device]IOLimits, error) {
	return parseDeviceRecords(data, parseIOLimits)
}

// ParseIOWeights decodes io.weight. A default weight is required. Invalid
// records match os.ErrInvalid and return a zero IOWeights.
func ParseIOWeights(data []byte) (IOWeights, error) {
	weights := IOWeights{Devices: make(map[Device]IOWeight)}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return IOWeights{}, os.ErrInvalid
		}

		weight, err := parseIOWeight(fields[1])
		if err != nil {
			return IOWeights{}, err
		}
		if fields[0] == "default" {
			if weights.Default != 0 {
				return IOWeights{}, os.ErrInvalid
			}

			weights.Default = weight
			continue
		}

		device, err := parseDevice(fields[0])
		if err != nil {
			return IOWeights{}, err
		}
		if _, exists := weights.Devices[device]; exists {
			return IOWeights{}, os.ErrInvalid
		}

		weights.Devices[device] = weight
	}
	if weights.Default == 0 {
		return IOWeights{}, os.ErrInvalid
	}
	return weights, nil
}

// ParseIOStat decodes io.stat, retaining fields added by device policies.
// An empty file yields an empty map. Invalid records return no partial result
// and match os.ErrInvalid.
func ParseIOStat(data []byte) (map[Device]IOStat, error) {
	return parseDeviceRecords(data, parseIOStat)
}

// Device identifies a Linux block device by its major and minor numbers.
type Device struct {
	// Major is the 12-bit Linux device major number.
	Major uint32
	// Minor is the 20-bit Linux device minor number.
	Minor uint32
}

func (device Device) valid() bool {
	return device.Major < 1<<deviceMajorBits && device.Minor < 1<<deviceMinorBits
}

func (device Device) text() string {
	return strconv.FormatUint(uint64(device.Major), 10) + ":" + strconv.FormatUint(uint64(device.Minor), 10)
}

// IORate is a positive finite rate or UnlimitedIORate. Zero leaves a field
// unchanged when updating io.max.
type IORate uint64

// UnlimitedIORate clears an io.max field at this level. Ancestor limits apply.
const UnlimitedIORate IORate = math.MaxUint64

// IOLimits holds the four io.max fields for one device.
type IOLimits struct {
	// ReadBPS is read throughput in bytes per second.
	ReadBPS IORate
	// WriteBPS is write throughput in bytes per second.
	WriteBPS IORate
	// ReadIOPS is read operations per second. Finite values are below 2³²−1.
	ReadIOPS IORate
	// WriteIOPS is write operations per second. Finite values are below 2³²−1.
	WriteIOPS IORate
}

// IOWeight is a relative share from 1 to 10000.
type IOWeight uint16

// InheritIOWeight removes a device override and restores the group's default.
const InheritIOWeight IOWeight = 0

func (weight IOWeight) valid() bool {
	return weight >= 1 && weight <= 10000
}

// IOWeights is an io.weight snapshot of the group default and device overrides.
type IOWeights struct {
	// Devices contains explicit per-device overrides. An absent device uses Default.
	Devices map[Device]IOWeight
	// Default applies to devices without an explicit override.
	Default IOWeight
}

// IOStat is an io.stat snapshot for one device. The six standard counters
// report bytes and operations. A device can appear before Linux has counters
// for it, in which case the fields are zero.
type IOStat struct {
	// Other holds additional fields as Linux text, including fractional values.
	Other map[string]string
	// ReadBytes counts bytes read.
	ReadBytes uint64
	// WriteBytes counts bytes written.
	WriteBytes uint64
	// DiscardBytes counts bytes discarded.
	DiscardBytes uint64
	// ReadIOs counts read operations.
	ReadIOs uint64
	// WriteIOs counts write operations.
	WriteIOs uint64
	// DiscardIOs counts discard operations.
	DiscardIOs uint64
}

// IOMax reads io.max by device. Linux omits devices with no configured limit.
func (g *Group) IOMax() (map[Device]IOLimits, error) {
	data, err := g.read("io.max")
	if err != nil {
		return nil, err
	}

	return ParseIOMax(data)
}

// SetIOMax updates one device's io.max record in one write. Zero fields are
// omitted and at least one field must be set. UnlimitedIORate resets a field.
// Invalid device numbers, an empty update, and IOPS values Linux would clamp
// to unlimited match os.ErrInvalid before opening the control file.
func (g *Group) SetIOMax(device Device, limits IOLimits) error {
	const name = "io.max"
	fields := [...]IORate{limits.ReadBPS, limits.WriteBPS, limits.ReadIOPS, limits.WriteIOPS}
	if !device.valid() || limits == (IOLimits{}) {
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}

	var command strings.Builder
	command.WriteString(device.text())
	for index, rate := range fields {
		if rate == 0 {
			continue
		}
		if !validIORate(index, rate) {
			return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
		}

		command.WriteByte(' ')
		command.WriteString(ioLimitKeys[index])
		command.WriteByte('=')
		if rate == UnlimitedIORate {
			command.WriteString("max")
		} else {
			command.WriteString(strconv.FormatUint(uint64(rate), 10))
		}
	}
	return g.write(name, []byte(command.String()))
}

// IOWeights reads the default weight and device overrides from io.weight.
func (g *Group) IOWeights() (IOWeights, error) {
	data, err := g.read("io.weight")
	if err != nil {
		return IOWeights{}, err
	}

	return ParseIOWeights(data)
}

// SetIOWeight writes the group's default io.weight. Device overrides remain
// in place. Linux's initial default is 100.
func (g *Group) SetIOWeight(weight IOWeight) error {
	const name = "io.weight"
	if !weight.valid() {
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}

	return g.write(name, []byte("default "+strconv.FormatUint(uint64(weight), 10)))
}

// SetDeviceIOWeight updates one io.weight override. InheritIOWeight removes
// the override. The effect on I/O scheduling depends on the device's policy.
func (g *Group) SetDeviceIOWeight(device Device, weight IOWeight) error {
	const name = "io.weight"
	if !device.valid() || (weight != InheritIOWeight && !weight.valid()) {
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}

	var value string
	if weight == InheritIOWeight {
		value = "default"
	} else {
		value = strconv.FormatUint(uint64(weight), 10)
	}
	return g.write(name, []byte(device.text()+" "+value))
}

// IOStat reads the current io.stat snapshot. Counter attribution depends on
// Linux's block accounting and writeback support.
func (g *Group) IOStat() (map[Device]IOStat, error) {
	data, err := g.read("io.stat")
	if err != nil {
		return nil, err
	}

	return ParseIOStat(data)
}

const (
	deviceMajorBits = 12
	deviceMinorBits = 20
)

var ioLimitKeys = [...]string{"rbps", "wbps", "riops", "wiops"}

func parseDevice(text string) (Device, error) {
	majorText, minorText, found := strings.Cut(text, ":")
	if !found {
		return Device{}, os.ErrInvalid
	}

	major, err := strconv.ParseUint(majorText, 10, deviceMajorBits)
	if err != nil {
		return Device{}, os.ErrInvalid
	}

	minor, err := strconv.ParseUint(minorText, 10, deviceMinorBits)
	if err != nil {
		return Device{}, os.ErrInvalid
	}

	return Device{Major: uint32(major), Minor: uint32(minor)}, nil
}

func parseIOWeight(text string) (IOWeight, error) {
	value, err := strconv.ParseUint(text, 10, 16)
	weight := IOWeight(value)
	if err != nil || !weight.valid() {
		return 0, os.ErrInvalid
	}
	return weight, nil
}

func parseDeviceRecords[T any](data []byte, parse func([]string) (T, error)) (map[Device]T, error) {
	records := make(map[Device]T)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}

		device, err := parseDevice(fields[0])
		if err != nil {
			return nil, err
		}
		if _, exists := records[device]; exists {
			return nil, os.ErrInvalid
		}

		record, err := parse(fields[1:])
		if err != nil {
			return nil, err
		}

		records[device] = record
	}
	return records, nil
}

func parseIOLimits(fields []string) (IOLimits, error) {
	var rates [len(ioLimitKeys)]IORate
	if len(fields) != len(rates) {
		return IOLimits{}, os.ErrInvalid
	}

	for _, field := range fields {
		key, value, found := strings.Cut(field, "=")
		if !found {
			return IOLimits{}, os.ErrInvalid
		}

		index := slices.Index(ioLimitKeys[:], key)
		if index < 0 || rates[index] != 0 {
			return IOLimits{}, os.ErrInvalid
		}
		if value == "max" {
			rates[index] = UnlimitedIORate
			continue
		}

		parsed, err := decimal(value)
		rate := IORate(parsed)
		if err != nil || rate == UnlimitedIORate || !validIORate(index, rate) {
			return IOLimits{}, os.ErrInvalid
		}

		rates[index] = rate
	}
	return IOLimits{ReadBPS: rates[0], WriteBPS: rates[1], ReadIOPS: rates[2], WriteIOPS: rates[3]}, nil
}

func validIORate(index int, rate IORate) bool {
	return rate != 0 && (index < 2 || rate == UnlimitedIORate || rate < math.MaxUint32)
}

func parseIOStat(fields []string) (IOStat, error) {
	var stat IOStat
	counters := map[string]*uint64{
		"rbytes": &stat.ReadBytes, "wbytes": &stat.WriteBytes, "dbytes": &stat.DiscardBytes,
		"rios": &stat.ReadIOs, "wios": &stat.WriteIOs, "dios": &stat.DiscardIOs,
	}
	seen := make(map[string]bool)
	for _, field := range fields {
		key, value, found := strings.Cut(field, "=")
		if !found || key == "" || value == "" || seen[key] {
			return IOStat{}, os.ErrInvalid
		}

		seen[key] = true

		counter, known := counters[key]
		if known {
			parsed, err := decimal(value)
			if err != nil {
				return IOStat{}, err
			}

			*counter = parsed
		} else {
			if stat.Other == nil {
				stat.Other = make(map[string]string)
			}
			stat.Other[key] = value
		}
	}
	return stat, nil
}
