//go:build linux

package perf

import (
	"bytes"
	"encoding/binary"
	"io"
	"math/bits"
	"os"

	"golang.org/x/sys/unix"
)

// SampleFields selects the fields present in every sample. Zero selects a
// header-only sample.
type SampleFields uint64

// SampleIP includes the sampled instruction pointer.
const SampleIP SampleFields = unix.PERF_SAMPLE_IP

// SampleTID includes the process and thread IDs in the observer's PID namespace.
const SampleTID SampleFields = unix.PERF_SAMPLE_TID

// SampleTime includes the event clock timestamp in nanoseconds.
const SampleTime SampleFields = unix.PERF_SAMPLE_TIME

// SampleID includes the kernel's primary event ID.
const SampleID SampleFields = unix.PERF_SAMPLE_ID

// SampleCPU includes the logical CPU number.
const SampleCPU SampleFields = unix.PERF_SAMPLE_CPU

// SamplePeriod includes the current period in event units.
const SamplePeriod SampleFields = unix.PERF_SAMPLE_PERIOD

// SampleCallchain includes a variable-length array of instruction pointers and
// Linux's context markers.
const SampleCallchain SampleFields = unix.PERF_SAMPLE_CALLCHAIN

const (
	supportedSampleFields = SampleIP | SampleTID | SampleTime | SampleID | SampleCPU | SamplePeriod | SampleCallchain
	recordHeaderSize      = 8
)

// RecordType identifies a Linux PERF_RECORD_* value.
type RecordType uint32

// RecordSample contains the sample fields selected when opening the event.
const RecordSample RecordType = unix.PERF_RECORD_SAMPLE

// RecordLost reports records dropped from the forward ring for lack of space.
const RecordLost RecordType = unix.PERF_RECORD_LOST

// RecordLostSamples reports samples lost by the event's PMU.
const RecordLostSamples RecordType = unix.PERF_RECORD_LOST_SAMPLES

// RecordThrottle reports that Linux throttled the event.
const RecordThrottle RecordType = unix.PERF_RECORD_THROTTLE

// RecordUnthrottle reports that Linux resumed the throttled event.
const RecordUnthrottle RecordType = unix.PERF_RECORD_UNTHROTTLE

// DecodeRecord decodes exactly one native-endian record from a forward ring
// with the given sample fields and no sample_id_all trailers. For data from
// another producer, supply its sample layout and interpret timestamps in its
// clock domain. A short header or record matches io.ErrUnexpectedEOF. Unknown
// sample fields, trailing bytes, and inconsistent layouts match os.ErrInvalid.
// Returned data is independent of the input.
func DecodeRecord(data []byte, fields SampleFields) (Record, error) {
	if fields & ^(supportedSampleFields|registerFields) != 0 {
		return Record{}, os.ErrInvalid
	}

	record, err := decodeRecord(data, fields)
	if err != nil {
		return Record{}, err
	}

	record.Payload = bytes.Clone(record.Payload)
	return record, nil
}

// RecordHeader preserves the complete Linux perf_event_header.
type RecordHeader struct {
	// Type identifies the record and may be an unknown Linux value.
	Type RecordType

	// Misc preserves the record's native flags, including unknown bits.
	Misc uint16

	// Size is the entire native record size in bytes, including the header.
	Size uint16
}

// Sample contains the fields selected by the event. Unselected fields are zero.
type Sample struct {
	// Callchain contains the native entries, including context markers.
	// The caller owns the slice. It is nil when there are no entries.
	Callchain []uint64

	// IP is the sampled instruction pointer.
	IP uint64

	// Time is the timestamp in nanoseconds. [OpenSampler] uses CLOCK_MONOTONIC.
	Time uint64

	// ID is the primary event ID.
	ID uint64

	// Period is the sampling period at the time of this record.
	Period uint64

	// PID is the sampled process ID.
	PID uint32

	// TID is the sampled thread ID.
	TID uint32

	// CPU is the logical CPU number.
	CPU uint32
}

// Lost describes one Linux loss notification.
type Lost struct {
	// ID identifies the event for RecordLost. It is zero for RecordLostSamples,
	// whose payload carries only the lost count.
	ID uint64

	// Count is the number of lost records or samples, as indicated by the header.
	Count uint64
}

// Throttle describes a change in throttling.
type Throttle struct {
	// Time is the event clock timestamp in nanoseconds.
	Time uint64

	// ID is the primary event ID.
	ID uint64

	// StreamID identifies the event instance that produced the record.
	StreamID uint64
}

// Record is one complete perf ring record. Header.Type selects the populated
// body. All slices belong to the caller and survive subsequent reads and Close.
type Record struct {
	// Payload preserves the bytes following the header of an unknown record.
	// For a register sample it holds the native suffix decoded by Registers.
	Payload []byte

	// Sample is populated for RecordSample.
	Sample Sample

	// Throttle is populated for RecordThrottle and RecordUnthrottle.
	Throttle Throttle

	// Lost is populated for RecordLost and RecordLostSamples.
	Lost Lost

	// Header describes the record type, flags, and native size.
	Header RecordHeader
}

// decodeRecord borrows the payload of unknown records. Its caller either owns
// the input or copies the payload before returning it.
func decodeRecord(data []byte, fields SampleFields) (Record, error) {
	header, err := decodeRecordHeader(data)
	if err != nil {
		return Record{}, err
	}

	record := Record{Header: header}
	payload := data[recordHeaderSize:]
	if header.Type != RecordSample {
		return decodeControlRecord(record, payload)
	}

	if fields&registerFields != 0 {
		plain := fields &^ registerFields
		size, err := samplePrefixSize(payload, plain)
		if err != nil {
			return Record{}, err
		}
		record.Payload = payload[size:]
		if _, _, err := record.Registers(fields); err != nil {
			return Record{}, err
		}
		payload = payload[:size]
		fields = plain
	}
	sample, err := decodeSample(payload, fields)
	if err != nil {
		return Record{}, err
	}

	record.Sample = sample
	return record, nil
}

func decodeControlRecord(record Record, payload []byte) (Record, error) {
	switch record.Header.Type {
	case RecordLost:
		if len(payload) != 2*wordSize {
			return Record{}, os.ErrInvalid
		}

		record.Lost = Lost{ID: readWord(payload, 0), Count: readWord(payload, 1)}
	case RecordLostSamples:
		if len(payload) != wordSize {
			return Record{}, os.ErrInvalid
		}

		record.Lost = Lost{Count: readWord(payload, 0)}
	case RecordThrottle, RecordUnthrottle:
		if len(payload) != 3*wordSize {
			return Record{}, os.ErrInvalid
		}

		record.Throttle = Throttle{Time: readWord(payload, 0), ID: readWord(payload, 1), StreamID: readWord(payload, 2)}
	default:
		record.Payload = payload
	}
	return record, nil
}

func decodeRecordHeader(data []byte) (RecordHeader, error) {
	if len(data) < recordHeaderSize {
		return RecordHeader{}, io.ErrUnexpectedEOF
	}

	size := binary.NativeEndian.Uint16(data[6:])
	if int(size) > len(data) {
		return RecordHeader{}, io.ErrUnexpectedEOF
	}
	if size < recordHeaderSize || int(size) < len(data) {
		return RecordHeader{}, os.ErrInvalid
	}

	return RecordHeader{
		Type: RecordType(binary.NativeEndian.Uint32(data)),
		Misc: binary.NativeEndian.Uint16(data[4:]),
		Size: size,
	}, nil
}

func decodeSample(data []byte, fields SampleFields) (Sample, error) {
	// Each selected field uses one native word before any callchain entries.
	minimum := bits.OnesCount64(uint64(fields)) * wordSize
	if len(data) < minimum {
		return Sample{}, os.ErrInvalid
	}

	var sample Sample
	if fields&SampleIP != 0 {
		sample.IP = readWord(data, 0)
		data = data[wordSize:]
	}
	if fields&SampleTID != 0 {
		sample.PID = binary.NativeEndian.Uint32(data)
		sample.TID = binary.NativeEndian.Uint32(data[4:])
		data = data[wordSize:]
	}
	if fields&SampleTime != 0 {
		sample.Time = readWord(data, 0)
		data = data[wordSize:]
	}
	if fields&SampleID != 0 {
		sample.ID = readWord(data, 0)
		data = data[wordSize:]
	}
	if fields&SampleCPU != 0 {
		sample.CPU = binary.NativeEndian.Uint32(data)
		data = data[wordSize:]
	}
	if fields&SamplePeriod != 0 {
		sample.Period = readWord(data, 0)
		data = data[wordSize:]
	}
	if fields&SampleCallchain == 0 {
		if len(data) != 0 {
			return Sample{}, os.ErrInvalid
		}
		return sample, nil
	}

	return decodeCallchain(sample, data)
}

func decodeCallchain(sample Sample, data []byte) (Sample, error) {
	count := readWord(data, 0)
	entries := data[wordSize:]
	entryCount := len(entries) / wordSize
	if len(entries)%wordSize != 0 || count != uint64(entryCount) {
		return Sample{}, os.ErrInvalid
	}
	if entryCount > 0 {
		sample.Callchain = make([]uint64, entryCount)
		for index := range sample.Callchain {
			sample.Callchain[index] = readWord(entries, index)
		}
	}
	return sample, nil
}

// Register blocks follow the ordinary sample fields, including any callchain.
func samplePrefixSize(data []byte, fields SampleFields) (int, error) {
	size := bits.OnesCount64(uint64(fields)) * wordSize
	if len(data) < size {
		return 0, os.ErrInvalid
	}
	if fields&SampleCallchain != 0 {
		count := readWord(data[size-wordSize:], 0)
		if count > uint64(len(data[size:])/wordSize) {
			return 0, os.ErrInvalid
		}
		size += int(count) * wordSize //nolint:gosec // Bounded by the remaining bytes in a uint16-sized record.
	}
	return size, nil
}
