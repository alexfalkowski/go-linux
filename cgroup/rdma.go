//go:build linux

package cgroup

import (
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ParseRDMAMax decodes rdma.max, preserving device and resource names. An empty
// file yields an empty map. Malformed records match os.ErrInvalid and return
// no partial snapshot.
func ParseRDMAMax(data []byte) (map[RDMADevice]map[RDMAResource]Limit, error) {
	return parseRDMARecords(data, parseRDMALimit)
}

// ParseRDMACurrent decodes rdma.current and preserves unknown counters. Linux
// prints max for a saturated HCA counter, which is decoded as 2³¹−1. An empty
// file yields an empty map. Malformed records match os.ErrInvalid and return
// no partial snapshot.
func ParseRDMACurrent(data []byte) (map[RDMADevice]map[RDMAResource]uint64, error) {
	return parseRDMARecords(data, parseRDMAUsage)
}

// RDMADevice is the device key in rdma.max and rdma.current. A unique name
// forms its own key, such as "rxe0". Linux 7.3 and later disambiguate names
// shared across network namespaces with an unsigned 32-bit decimal index, as
// in "rxe0 index=5". Use one space and no leading zeroes in the index. Keys
// from either snapshot can be passed to SetRDMAMax.
type RDMADevice string

func (device RDMADevice) valid() bool {
	// IB_DEVICE_NAME_MAX includes the terminating NUL.
	const maxNameBytes = 63

	name, index, indexed := strings.Cut(string(device), " index=")
	validName := len(name) <= maxNameBytes && rdmaToken(name) && !strings.ContainsRune(name, '/')
	if !validName || !indexed {
		return validName
	}

	value, err := strconv.ParseUint(index, 10, 32)
	if err != nil {
		return false
	}

	return strconv.FormatUint(value, 10) == index
}

// RDMAResource is an RDMA controller resource name. Reads retain unknown names.
type RDMAResource string

// HCAHandle counts open userspace RDMA contexts for one host channel adapter.
const HCAHandle RDMAResource = "hca_handle"

// HCAObject counts userspace RDMA objects such as protection domains.
const HCAObject RDMAResource = "hca_object"

// RDMAMax reads local limits for the registered devices listed in rdma.max.
// Max clears the cap at this level. An absent device has no record in this
// snapshot. A missing control file matches os.ErrNotExist.
func (g *Group) RDMAMax() (map[RDMADevice]map[RDMAResource]Limit, error) {
	data, err := g.read("rdma.max")
	if err != nil {
		return nil, err
	}

	return ParseRDMAMax(data)
}

// SetRDMAMax updates the supplied resources for one device in a single write.
// Omitted resources retain their limits. Finite limits range from 0 to 2³¹−2.
// Max removes the local cap. Ancestor caps still apply to new charges.
// An invalid device key, empty update, or out-of-range value matches
// os.ErrInvalid. Unknown resources match EOPNOTSUPP. Linux reports ENODEV for
// an unregistered device. Kernels supporting indexed keys report ENOTUNIQ for
// an ambiguous name without an index. File and permission errors retain their errno.
func (g *Group) SetRDMAMax(device RDMADevice, limits map[RDMAResource]Limit) error {
	const name = "rdma.max"
	if !device.valid() || len(limits) == 0 {
		return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
	}

	var command strings.Builder
	command.WriteString(string(device))
	for _, resource := range slices.Sorted(maps.Keys(limits)) {
		if !knownRDMAResource(resource) {
			return &os.PathError{Op: "write", Path: name, Err: unix.EOPNOTSUPP}
		}

		limit := limits[resource]
		if limit >= math.MaxInt32 {
			return &os.PathError{Op: "write", Path: name, Err: os.ErrInvalid}
		}

		value, err := limit.MarshalText()
		if err != nil {
			return &os.PathError{Op: "write", Path: name, Err: err}
		}

		command.WriteByte(' ')
		command.WriteString(string(resource))
		command.WriteByte('=')
		command.Write(value)
	}
	return g.write(name, []byte(command.String()))
}

// RDMACurrent reads usage for each registered device, including charges from
// descendants. Charges follow the allocating group until the resource is
// released, including after a process migrates. A missing control file matches
// os.ErrNotExist.
func (g *Group) RDMACurrent() (map[RDMADevice]map[RDMAResource]uint64, error) {
	data, err := g.read("rdma.current")
	if err != nil {
		return nil, err
	}

	return ParseRDMACurrent(data)
}

func parseRDMARecords[T any](data []byte, parse func(RDMAResource, string) (T, error)) (map[RDMADevice]map[RDMAResource]T, error) {
	devices := make(map[RDMADevice]map[RDMAResource]T)
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.FieldsFunc(line, rdmaSpace)
		if len(fields) == 0 {
			continue
		}

		device := RDMADevice(fields[0])
		fields = fields[1:]
		if len(fields) > 0 && strings.HasPrefix(fields[0], "index=") {
			device += RDMADevice(" " + fields[0])
			fields = fields[1:]
		}
		_, duplicate := devices[device]
		if !device.valid() || duplicate || len(fields) == 0 {
			return nil, os.ErrInvalid
		}

		resources, err := parseRDMAResources(fields, parse)
		if err != nil {
			return nil, err
		}

		devices[device] = resources
	}
	return devices, nil
}

func parseRDMAResources[T any](fields []string, parse func(RDMAResource, string) (T, error)) (map[RDMAResource]T, error) {
	resources := make(map[RDMAResource]T, len(fields))
	for _, field := range fields {
		key, value, found := strings.Cut(field, "=")
		resource := RDMAResource(key)
		_, duplicate := resources[resource]
		if !found || !rdmaToken(key) || key == "index" || duplicate {
			return nil, os.ErrInvalid
		}

		quantity, err := parse(resource, value)
		if err != nil {
			return nil, err
		}

		resources[resource] = quantity
	}
	return resources, nil
}

func parseRDMALimit(resource RDMAResource, value string) (Limit, error) {
	var limit Limit
	if err := limit.UnmarshalText([]byte(value)); err != nil {
		return 0, err
	}
	if knownRDMAResource(resource) && limit >= math.MaxInt32 {
		return 0, os.ErrInvalid
	}
	return limit, nil
}

func parseRDMAUsage(resource RDMAResource, value string) (uint64, error) {
	known := knownRDMAResource(resource)
	if known && value == "max" {
		return math.MaxInt32, nil
	}

	usage, err := decimal(value)
	if err != nil {
		return 0, err
	}
	if known && usage > math.MaxInt32 {
		return 0, os.ErrInvalid
	}
	return usage, nil
}

func knownRDMAResource(resource RDMAResource) bool {
	return resource == HCAHandle || resource == HCAObject
}

func rdmaToken(text string) bool {
	return text != "" && !strings.ContainsRune(text, 0) && strings.IndexFunc(text, rdmaSpace) == -1
}

func rdmaSpace(r rune) bool {
	return r == ' ' || (r >= '\t' && r <= '\r')
}
