//go:build linux

package perf

import (
	"errors"
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

// MaxGroupEvents is the maximum number of events [OpenGroup] accepts,
// including the leader. The group's read record fits Linux's 16 KiB limit.
const MaxGroupEvents = (16*1024 - 3*wordSize) / (2 * wordSize)

// GroupReading is a group snapshot with the leader's cumulative scheduling times.
type GroupReading struct {
	// Counts contains the leader followed by members in the order supplied to
	// OpenGroup. The result slice belongs to the caller.
	Counts []Count

	// TimeEnabled is the leader's accumulated enabled time in nanoseconds.
	TimeEnabled uint64

	// TimeRunning is the leader's accumulated scheduled time in nanoseconds.
	TimeRunning uint64
}

// OpenGroup acquires a disabled event group for one target. The leader and
// members must agree on inheritance. Only the leader can specify Pinned or
// Exclusive. With inheritance, arrange for the target to start new tasks only
// after OpenGroup returns so they inherit the complete group. The caller owns
// the group and must close it. On error, all acquired descriptors are closed.
func OpenGroup(target Target, leader Config, members ...Config) (*Group, error) {
	if len(members) >= MaxGroupEvents {
		return nil, os.NewSyscallError("perf_event_open", os.ErrInvalid)
	}

	pid, cpu, err := target.coordinates()
	if err != nil {
		return nil, os.NewSyscallError("perf_event_open", err)
	}

	attrs, err := groupAttributes(leader, members)
	if err != nil {
		return nil, os.NewSyscallError("perf_event_open", err)
	}

	if pid == 0 {
		// Each syscall must resolve the same calling thread as the leader.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	fd, err := openEvent(attrs[0], pid, cpu, -1, unix.PERF_ATTR_SIZE_VER0)
	if err != nil {
		return nil, err
	}

	descriptors := make([]int, 1, len(attrs))
	descriptors[0] = fd
	for _, attr := range attrs[1:] {
		member, err := openEvent(attr, pid, cpu, fd, unix.PERF_ATTR_SIZE_VER0)
		if err != nil {
			return nil, errors.Join(err, closeEvents(descriptors))
		}

		descriptors = append(descriptors, member)
	}
	return &Group{set: counterSet{descriptors: descriptors}}, nil
}

// Group owns one Linux event group. Linux schedules its members together.
// Membership stays fixed until Close. Its methods are safe for concurrent use.
// Coordinate measurement sequences with other users. Use it through a pointer
// and do not copy it after first use. The zero value reports os.ErrInvalid.
// After Close, methods report os.ErrClosed.
type Group struct {
	set counterSet
}

// Enable starts or resumes counting for the whole group.
func (g *Group) Enable() error {
	return g.set.control(unix.PERF_EVENT_IOC_ENABLE, 0)
}

// Disable stops counting for the whole group, retaining values and times.
func (g *Group) Disable() error {
	return g.set.control(unix.PERF_EVENT_IOC_DISABLE, 0)
}

// Reset applies Linux's count reset to the whole group, with the same rules
// for timing and inheritance as [Counter.Reset].
func (g *Group) Reset() error {
	return g.set.control(unix.PERF_EVENT_IOC_RESET, unix.PERF_IOC_FLAG_GROUP)
}

// IDs returns the kernel event IDs with the leader first, followed by members
// in the order supplied to OpenGroup. The result slice belongs to the caller.
func (g *Group) IDs() ([]uint64, error) {
	set := &g.set
	set.mu.Lock()
	defer set.mu.Unlock()

	if err := set.stateError(); err != nil {
		return nil, err
	}

	ids := make([]uint64, len(set.descriptors))
	for index, fd := range set.descriptors {
		id, err := eventID(fd)
		if err != nil {
			return nil, err
		}

		ids[index] = id
	}
	return ids, nil
}

// Read takes one snapshot from the leader. Counts are raw. An empty record
// from an unschedulable pinned leader is reported as io.EOF. If an inherited
// group is incompatible with the parent, Linux may report ECHILD.
func (g *Group) Read() (GroupReading, error) {
	count := len(g.set.descriptors)
	const headerWords = 3
	const entryWords = 2
	record := make([]byte, (headerWords+entryWords*count)*wordSize)
	if err := g.set.read(record); err != nil {
		return GroupReading{}, err
	}
	if readWord(record, 0) != uint64(count) {
		return GroupReading{}, os.NewSyscallError("perf_event read", unix.EIO)
	}

	counts := make([]Count, count)
	for index := range counts {
		word := headerWords + entryWords*index
		counts[index] = Count{Value: readWord(record, word), ID: readWord(record, word+1)}
	}
	return GroupReading{Counts: counts, TimeEnabled: readWord(record, 1), TimeRunning: readWord(record, 2)}, nil
}

// Close releases every member and then the leader. Close attempts every
// release even if one fails, and leaves the group closed.
func (g *Group) Close() error {
	return g.set.close()
}

func groupAttributes(leader Config, members []Config) ([]unix.PerfEventAttr, error) {
	attr, err := leader.attributes()
	if err != nil {
		return nil, err
	}

	attr.Bits |= unix.PerfBitDisabled
	attr.Read_format |= unix.PERF_FORMAT_GROUP
	attrs := make([]unix.PerfEventAttr, 1+len(members))
	attrs[0] = attr

	for index, member := range members {
		leaderOnlyFlags := member.Flags&(Pinned|Exclusive) != 0
		inheritanceMismatch := member.Flags&Inherit != leader.Flags&Inherit
		if leaderOnlyFlags || inheritanceMismatch {
			return nil, os.ErrInvalid
		}

		attr, err := member.attributes()
		if err != nil {
			return nil, err
		}

		attrs[index+1] = attr
	}
	return attrs, nil
}
