//go:build linux

package perf_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/perf"
	"github.com/stretchr/testify/require"
)

func FuzzDecodeRecord(f *testing.F) {
	const fieldsWithRegisters = allSampleFields | perf.SampleUserRegisters | perf.SampleInterruptRegisters
	f.Add(test.PerfRegisterSample(1), uint64(fieldsWithRegisters))
	f.Add(test.PerfRegisterSample(2), uint64(fieldsWithRegisters))
	f.Add(test.PerfNativeSample(2, 4, 8), uint64(allSampleFields))
	f.Add(test.PerfNativeSample(0), uint64(allSampleFields))
	f.Add(test.PerfNativeHeaderOnlySample(), uint64(0))
	for _, data := range test.PerfNativeControlRecords() {
		f.Add(data, uint64(allSampleFields))
	}
	f.Add(test.PerfNativeUnknownRecord(), uint64(0))

	f.Fuzz(func(t *testing.T, data []byte, fields uint64) {
		record, err := perf.DecodeRecord(data, perf.SampleFields(fields)&fieldsWithRegisters)
		if err != nil {
			require.Equal(t, perf.Record{}, record)
			return
		}
		require.Equal(t, len(data), int(record.Header.Size))
		require.LessOrEqual(t, len(record.Sample.Callchain)*8, len(data))
	})
}
