//go:build linux

package test

import (
	"encoding/binary"
	"math"

	"golang.org/x/sys/unix"
)

// PerfUserExactIP preserves the Linux miscellaneous flags used by the sample fixture.
const PerfUserExactIP = unix.PERF_RECORD_MISC_USER | unix.PERF_RECORD_MISC_EXACT_IP

// PerfUserContext preserves the native unsigned representation of the callchain
// marker for userspace.
const PerfUserContext = math.MaxUint64 + unix.PERF_CONTEXT_USER + 1

// PerfNativeSample builds a Linux sample containing IP, TID, time, ID, CPU,
// period, and the given native callchain entries. The count can deliberately
// disagree with the entries for decoder tests.
func PerfNativeSample(count uint64, entries ...uint64) []byte {
	payload := binary.NativeEndian.AppendUint64(nil, 0x12345678)
	payload = binary.NativeEndian.AppendUint32(payload, 103)
	payload = binary.NativeEndian.AppendUint32(payload, 107)
	payload = binary.NativeEndian.AppendUint64(payload, 211)
	payload = binary.NativeEndian.AppendUint64(payload, 313)
	payload = binary.NativeEndian.AppendUint32(payload, 17)
	payload = binary.NativeEndian.AppendUint32(payload, 0)
	payload = binary.NativeEndian.AppendUint64(payload, 419)
	payload = binary.NativeEndian.AppendUint64(payload, count)
	for _, entry := range entries {
		payload = binary.NativeEndian.AppendUint64(payload, entry)
	}
	return perfNativeRecord(unix.PERF_RECORD_SAMPLE, PerfUserExactIP, payload)
}

// PerfNativeHeaderOnlySample builds a record with no sampled fields.
func PerfNativeHeaderOnlySample() []byte {
	return perfNativeRecord(unix.PERF_RECORD_SAMPLE, 0, nil)
}

// PerfNativeControlRecords returns native ring loss, PMU loss, throttle, and
// unthrottle records in that order, without sample_id_all trailers.
func PerfNativeControlRecords() [4][]byte {
	lost := binary.NativeEndian.AppendUint64(nil, 509)
	lost = binary.NativeEndian.AppendUint64(lost, 23)
	lostSamples := binary.NativeEndian.AppendUint64(nil, 29)
	throttle := binary.NativeEndian.AppendUint64(nil, 607)
	throttle = binary.NativeEndian.AppendUint64(throttle, 509)
	throttle = binary.NativeEndian.AppendUint64(throttle, 701)
	return [4][]byte{
		perfNativeRecord(unix.PERF_RECORD_LOST, 0, lost),
		perfNativeRecord(unix.PERF_RECORD_LOST_SAMPLES, 0, lostSamples),
		perfNativeRecord(unix.PERF_RECORD_THROTTLE, 0, throttle),
		perfNativeRecord(unix.PERF_RECORD_UNTHROTTLE, 0, throttle),
	}
}

// PerfNativeUnknownRecord builds an unknown record with miscellaneous bits
// and a recognizable opaque payload.
func PerfNativeUnknownRecord() []byte {
	return perfNativeRecord(0x1234, 0xa000, []byte{1, 5, 9, 13, 17, 21, 25, 29})
}

// PerfNativeRecordSize replaces the size in a complete native perf header.
func PerfNativeRecordSize(data []byte, size uint16) {
	binary.NativeEndian.PutUint16(data[6:], size)
}

func perfNativeRecord(kind uint32, misc uint16, payload []byte) []byte {
	const headerSize = 8
	data := binary.NativeEndian.AppendUint32(nil, kind)
	data = binary.NativeEndian.AppendUint16(data, misc)
	data = binary.NativeEndian.AppendUint16(data, uint16(headerSize+len(payload))) //nolint:gosec // All callers supply small, fixed-size fixtures.
	return append(data, payload...)
}

// PerfRegisterSample appends a user SIMD block and an unavailable interrupt
// context to a sample containing one callchain entry.
func PerfRegisterSample(count uint64) []byte {
	data := PerfNativeSample(1, 0x2222)
	words := []uint64{unix.PERF_SAMPLE_REGS_ABI_64 | 4, count, 2, 1, 1, 0x1111, 0x2222, 0x3333, 0}
	for _, word := range words {
		data = binary.NativeEndian.AppendUint64(data, word)
	}
	PerfNativeRecordSize(data, 144)
	return data
}
