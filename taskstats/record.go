//go:build linux

package taskstats

import (
	"bytes"
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/alexfalkowski/go-linux/v7/netlink"
	"golang.org/x/sys/unix"
)

// RecordKind identifies the scope of an exit accounting record.
type RecordKind uint8

const (
	// Task identifies the exiting Linux thread by TID.
	Task RecordKind = iota + 1
	// ThreadGroup identifies the process by TGID. Linux sends this record
	// with the final Task record when it has accumulated group accounting.
	ThreadGroup
)

// CPUTime counts microseconds of CPU execution as an unsigned kernel counter.
type CPUTime uint64

// Duration returns the CPU time in nanoseconds as a Go duration.
// It returns zero and false if the counter exceeds the range of time.Duration.
func (c CPUTime) Duration() (time.Duration, bool) {
	if c > CPUTime(math.MaxInt64/time.Microsecond) {
		return 0, false
	}
	return time.Duration(c) * time.Microsecond, true
}

// Record holds CPU accounting reported at exit with microsecond resolution.
// A process that stays single-threaded emits only a Task record.
// Kernels before Linux 7.2 can leave thread-group CPU times zero.
type Record struct {
	// UserCPU is the time spent executing in user mode.
	UserCPU CPUTime
	// SystemCPU is the time spent executing in kernel mode.
	SystemCPU CPUTime
	// ID is the TID for Task or the TGID for ThreadGroup in the initial PID namespace.
	ID uint32
	// Kind identifies whether the CPU times cover one thread or the whole process.
	Kind RecordKind
}

const (
	// Version 4 introduced the aligned basic-accounting layout.
	minStatsVersion = 4
	userCPUOffset   = 152
	systemCPUOffset = 160
	cpuStatsSize    = systemCPUOffset + 8
)

func registrationDatagram(messages []netlink.Message, request netlink.Header, portID uint32) ([]Record, bool, error) {
	var records []Record
	var acknowledged bool
	for _, message := range messages {
		if message.Header.Type == netlink.ErrorMessage {
			if acknowledged {
				return nil, false, netlink.ErrUnexpectedReply
			}
			if err := subscriptionAck(message, request, portID); err != nil {
				return nil, false, err
			}
			acknowledged = true
		} else {
			decoded, err := decodeMessage(message, request.Type)
			if err != nil {
				return nil, false, err
			}
			records = append(records, decoded...)
		}
	}
	if !acknowledged && len(records) == 0 {
		return nil, false, netlink.ErrMalformed
	}
	return records, acknowledged, nil
}

func subscriptionAck(message netlink.Message, request netlink.Header, portID uint32) error {
	wrongSequence := message.Header.Sequence != request.Sequence
	wrongPort := message.Header.PortID != portID && message.Header.PortID != 0
	if wrongSequence || wrongPort {
		return netlink.ErrUnexpectedReply
	}
	// Error diagnostics can borrow their payload after the receive buffer is reused.
	message.Data = bytes.Clone(message.Data)
	ack, err := netlink.ParseAcknowledgement(message)
	if ack.Request == nil {
		return netlink.ErrMalformed
	}
	if *ack.Request != request {
		return netlink.ErrUnexpectedReply
	}
	return err
}

func decodeRecords(messages []netlink.Message, family uint16) ([]Record, error) {
	var records []Record
	for _, message := range messages {
		decoded, err := decodeMessage(message, family)
		if err != nil {
			return nil, err
		}
		records = append(records, decoded...)
	}
	if len(records) == 0 {
		return nil, netlink.ErrMalformed
	}
	return records, nil
}

func decodeMessage(message netlink.Message, family uint16) ([]Record, error) {
	switch message.Header.Type {
	case netlink.Overrun:
		return nil, unix.ENOBUFS
	case family:
		if message.Header.PortID != 0 {
			return nil, netlink.ErrUnexpectedReply
		}
	default:
		return nil, netlink.ErrUnexpectedReply
	}

	attributes, err := exitAttributes(message.Data)
	if err != nil {
		return nil, err
	}
	return decodeAggregates(attributes)
}

func exitAttributes(data []byte) ([]netlink.Attribute, error) {
	var generic netlink.GenericMessage
	if err := generic.UnmarshalBinary(data); err != nil {
		return nil, err
	}
	if generic.Command != unix.TASKSTATS_CMD_NEW || generic.Reserved != 0 {
		return nil, netlink.ErrMalformed
	}
	return netlink.UnmarshalAttributes(generic.Data)
}

func decodeAggregates(attributes []netlink.Attribute) ([]Record, error) {
	var records []Record
	for _, attribute := range attributes {
		var kind RecordKind
		switch attribute.ID() {
		case unix.TASKSTATS_TYPE_AGGR_PID:
			kind = Task
		case unix.TASKSTATS_TYPE_AGGR_TGID:
			kind = ThreadGroup
		default:
			continue
		}

		record, err := decodeRecord(attribute.Data, kind)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		return nil, netlink.ErrMalformed
	}
	return records, nil
}

func decodeRecord(data []byte, kind RecordKind) (Record, error) {
	attributes, err := netlink.UnmarshalAttributes(data)
	if err != nil {
		return Record{}, err
	}

	idType := netlink.AttributeType(unix.TASKSTATS_TYPE_PID)
	if kind == ThreadGroup {
		idType = unix.TASKSTATS_TYPE_TGID
	}
	id, stats, err := aggregateFields(attributes, idType)
	if err != nil {
		return Record{}, err
	}
	user, system, err := decodeCPUTime(stats)
	if err != nil {
		return Record{}, err
	}
	return Record{Kind: kind, ID: id, UserCPU: user, SystemCPU: system}, nil
}

func aggregateFields(attributes []netlink.Attribute, idType netlink.AttributeType) (uint32, []byte, error) {
	var id uint32
	var stats []byte
	for _, attribute := range attributes {
		switch attribute.ID() {
		case unix.TASKSTATS_TYPE_PID, unix.TASKSTATS_TYPE_TGID:
			if id != 0 {
				return 0, nil, netlink.ErrMalformed
			}
			value, err := aggregateID(attribute, idType)
			if err != nil {
				return 0, nil, err
			}
			id = value
		case unix.TASKSTATS_TYPE_STATS:
			if attribute.Type != unix.TASKSTATS_TYPE_STATS || stats != nil {
				return 0, nil, netlink.ErrMalformed
			}
			stats = attribute.Data
		}
	}
	if id == 0 {
		return 0, nil, netlink.ErrMalformed
	}
	return id, stats, nil
}

func aggregateID(attribute netlink.Attribute, idType netlink.AttributeType) (uint32, error) {
	if attribute.Type != idType {
		return 0, netlink.ErrMalformed
	}
	id, err := attribute.Uint32()
	if err != nil || id == 0 {
		return 0, netlink.ErrMalformed
	}
	return id, nil
}

func decodeCPUTime(stats []byte) (CPUTime, CPUTime, error) {
	if len(stats) < cpuStatsSize {
		return 0, 0, netlink.ErrMalformed
	}
	version := binary.NativeEndian.Uint16(stats)
	if version < minStatsVersion {
		return 0, 0, netlink.ErrMalformed
	}
	user := binary.NativeEndian.Uint64(stats[userCPUOffset:])
	system := binary.NativeEndian.Uint64(stats[systemCPUOffset:])
	return CPUTime(user), CPUTime(system), nil
}

func subscriptionRequest(family uint16, attribute netlink.AttributeType, mask string) (netlink.Message, error) {
	attributes, err := netlink.MarshalAttributes([]netlink.Attribute{
		{Type: attribute, Data: append([]byte(mask), 0)},
	})
	if err != nil {
		return netlink.Message{}, err
	}
	generic := netlink.GenericMessage{Command: unix.TASKSTATS_CMD_GET, Version: unix.TASKSTATS_GENL_VERSION, Data: attributes}
	data, err := generic.MarshalBinary()
	if err != nil {
		return netlink.Message{}, err
	}
	return netlink.Message{Header: netlink.Header{Type: family, Flags: netlink.Request | netlink.Acknowledge}, Data: data}, nil
}

func cpuList(ids []int) string {
	var list strings.Builder
	for start := 0; start < len(ids); {
		end := start + 1
		for end < len(ids) && ids[end] == ids[end-1]+1 {
			end++
		}
		if start != 0 {
			list.WriteByte(',')
		}
		list.WriteString(strconv.Itoa(ids[start]))
		if end > start+1 {
			list.WriteByte('-')
			list.WriteString(strconv.Itoa(ids[end-1]))
		}
		start = end
	}
	return list.String()
}
