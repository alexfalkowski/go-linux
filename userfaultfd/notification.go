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

// Fork identifies an owned handler for a newly forked address space.
const Fork NotificationKind = forkEvent

// Remap identifies a move from Mapping.Start to Mapping.Destination.
const Remap NotificationKind = remapEvent

// Remove identifies a discard in progress. The range stays registered.
// Check the originating operation's result to confirm the discard succeeded.
const Remove NotificationKind = removeEvent

// Unmap identifies the removal of a virtual address range.
const Unmap NotificationKind = unmapEvent

// Notification carries one fault, fork, or mapping event from the kernel.
type Notification struct {
	// Child is populated for Fork. The reader owns it and must close it.
	Child *ChildHandler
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

func decodeMappingEvent(kind NotificationKind, record *[eventSize]byte) (MappingEvent, error) {
	start := binary.NativeEndian.Uint64(record[8:16])
	second := binary.NativeEndian.Uint64(record[16:24])
	switch kind {
	case Remap:
		length := binary.NativeEndian.Uint64(record[24:32])
		return MappingEvent{Start: start, Length: length, Destination: second}, nil
	case Remove, Unmap:
		if second <= start {
			return MappingEvent{}, unix.EPROTO
		}

		return MappingEvent{Start: start, Length: second - start}, nil
	default:
		return MappingEvent{}, unix.EPROTO
	}
}
