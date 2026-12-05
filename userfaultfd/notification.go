//go:build linux

package userfaultfd

import (
	"encoding/binary"

	"golang.org/x/sys/unix"
)

// NotificationKind identifies the Linux record returned by ReadNotification.
type NotificationKind uint8

// PageFault identifies a fault requiring page resolution.
const PageFault NotificationKind = pageFaultEvent

// Remap identifies a move from Mapping.Start to Mapping.Destination.
const Remap NotificationKind = remapEvent

// Remove identifies a discard in progress. The range stays registered.
// Check the originating operation's result to confirm the discard succeeded.
const Remove NotificationKind = removeEvent

// Unmap identifies the removal of a virtual address range.
const Unmap NotificationKind = unmapEvent

// Notification carries one fault or mapping event from the kernel.
type Notification struct {
	// Fault is populated for PageFault.
	Fault Event
	// Mapping is populated for Remap, Remove, or Unmap.
	Mapping MappingEvent
	// Kind selects the payload.
	Kind NotificationKind
}

// MappingEvent describes a kernel address range. One record can cover
// multiple registrations. Addresses describe the syscall and must never be
// dereferenced. Use the mapping owner's Bytes after the syscall returns.
type MappingEvent struct {
	// Start is the first virtual address of the affected range, in bytes.
	Start uint64
	// Length is the range's byte length. For Remap it describes the source
	// before relocation. The mapping owner reports the resulting size.
	Length uint64
	// Destination is the first virtual address after a Remap, or zero for
	// Remove and Unmap.
	Destination uint64
}

func decodeMappingEvent(kind NotificationKind, record *[eventSize]byte) (Notification, error) {
	start := binary.NativeEndian.Uint64(record[8:16])
	second := binary.NativeEndian.Uint64(record[16:24])
	switch kind {
	case Remap:
		length := binary.NativeEndian.Uint64(record[24:32])
		return Notification{Kind: kind, Mapping: MappingEvent{Start: start, Length: length, Destination: second}}, nil
	case Remove, Unmap:
		if second <= start {
			return Notification{}, unix.EPROTO
		}
		return Notification{Kind: kind, Mapping: MappingEvent{Start: start, Length: second - start}}, nil
	default:
		return Notification{}, unix.EPROTO
	}
}
