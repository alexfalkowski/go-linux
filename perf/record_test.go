//go:build linux

package perf_test

import (
	"io"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/perf"
	"github.com/stretchr/testify/require"
)

const allSampleFields = perf.SampleIP | perf.SampleTID | perf.SampleTime | perf.SampleID | perf.SampleCPU | perf.SamplePeriod | perf.SampleCallchain

func TestDecodeRecordPreservesNativeSampleLayout(t *testing.T) {
	data := test.PerfNativeSample(2, test.PerfUserContext, 0x87654321)

	record, err := perf.DecodeRecord(data, allSampleFields)
	require.NoError(t, err)
	require.Equal(t, perf.RecordHeader{Type: perf.RecordSample, Misc: test.PerfUserExactIP, Size: 80}, record.Header)
	require.Equal(t, perf.Sample{
		IP: 0x12345678, PID: 103, TID: 107, Time: 211, ID: 313, CPU: 17, Period: 419,
		Callchain: []uint64{test.PerfUserContext, 0x87654321},
	}, record.Sample)

	clear(data)
	require.Equal(t, []uint64{test.PerfUserContext, 0x87654321}, record.Sample.Callchain)
}

func TestDecodeRecordAcceptsHeaderOnlySample(t *testing.T) {
	data := test.PerfNativeHeaderOnlySample()

	record, err := perf.DecodeRecord(data, 0)
	require.NoError(t, err)
	require.Equal(t, perf.Record{Header: perf.RecordHeader{Type: perf.RecordSample, Size: 8}}, record)
}

func TestDecodeRecordPreservesLossAndThrottleDetails(t *testing.T) {
	data := test.PerfNativeControlRecords()
	scenarios := []struct {
		name     string
		data     []byte
		kind     perf.RecordType
		lost     perf.Lost
		throttle perf.Throttle
	}{
		{name: "ring loss", data: data[0], kind: perf.RecordLost, lost: perf.Lost{ID: 509, Count: 23}},
		{name: "PMU loss", data: data[1], kind: perf.RecordLostSamples, lost: perf.Lost{Count: 29}},
		{name: "throttled", data: data[2], kind: perf.RecordThrottle, throttle: perf.Throttle{Time: 607, ID: 509, StreamID: 701}},
		{name: "resumed", data: data[3], kind: perf.RecordUnthrottle, throttle: perf.Throttle{Time: 607, ID: 509, StreamID: 701}},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			record, err := perf.DecodeRecord(scenario.data, allSampleFields)
			require.NoError(t, err)
			require.Equal(t, scenario.kind, record.Header.Type)
			require.Equal(t, scenario.lost, record.Lost)
			require.Equal(t, scenario.throttle, record.Throttle)
		})
	}
}

func TestDecodeRecordCopiesUnknownPayload(t *testing.T) {
	data := test.PerfNativeUnknownRecord()

	record, err := perf.DecodeRecord(data, 0)
	require.NoError(t, err)
	clear(data)

	require.Equal(t, perf.RecordHeader{Type: 0x1234, Misc: 0xa000, Size: 16}, record.Header)
	require.Equal(t, []byte{1, 5, 9, 13, 17, 21, 25, 29}, record.Payload)
}

func TestDecodeRecordRejectsInconsistentBoundaries(t *testing.T) {
	sample := test.PerfNativeSample(0)
	shortSize := test.PerfNativeUnknownRecord()
	test.PerfNativeRecordSize(shortSize, 7)
	missingFields := test.PerfNativeHeaderOnlySample()
	scenarios := []struct {
		name   string
		data   []byte
		fields perf.SampleFields
		err    error
	}{
		{name: "short header", data: sample[:7], err: io.ErrUnexpectedEOF},
		{name: "short payload", data: sample[:len(sample)-1], err: io.ErrUnexpectedEOF},
		{name: "size inside header", data: shortSize, err: os.ErrInvalid},
		{name: "trailing bytes", data: append(sample, 0), fields: allSampleFields, err: os.ErrInvalid},
		{name: "unknown sample bits", data: sample, fields: 1 << 63, err: os.ErrInvalid},
		{name: "callchain count exceeds payload", data: test.PerfNativeSample(math.MaxUint64), fields: allSampleFields, err: os.ErrInvalid},
		{name: "callchain has trailing entries", data: test.PerfNativeSample(0, 1), fields: allSampleFields, err: os.ErrInvalid},
		{name: "layout exceeds the sample", data: missingFields, fields: allSampleFields, err: os.ErrInvalid},
		{name: "fields disagree with the sample", data: sample, fields: perf.SampleIP, err: os.ErrInvalid},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			record, err := perf.DecodeRecord(scenario.data, scenario.fields)
			require.ErrorIs(t, err, scenario.err)
			require.Equal(t, perf.Record{}, record)
		})
	}
}

func TestRegisterBlocksFollowCallchain(t *testing.T) {
	const fields = allSampleFields | perf.SampleUserRegisters | perf.SampleInterruptRegisters
	data := test.PerfRegisterSample(1)
	record, err := perf.DecodeRecord(data, fields)
	require.NoError(t, err)
	clear(data)
	require.Equal(t, []uint64{0x2222}, record.Sample.Callchain)
	user, interrupt, err := record.Registers(fields)
	require.NoError(t, err)
	require.Equal(t, 2, user.VectorWords)
	require.Equal(t, 1, user.PredicateWords)
	require.Len(t, user.Vectors, 16)
	require.Len(t, user.Predicates, 8)
	require.Equal(t, byte(0x11), user.Vectors[0])
	require.Equal(t, byte(0x33), user.Predicates[0])
	require.Zero(t, interrupt)
	for _, count := range []uint64{0, 2, math.MaxUint64} {
		record, err = perf.DecodeRecord(test.PerfRegisterSample(count), fields)
		require.ErrorIs(t, err, os.ErrInvalid)
		require.Zero(t, record)
	}
}
