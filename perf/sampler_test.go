//go:build linux

package perf_test

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/perf"
	"github.com/stretchr/testify/require"
)

func TestOpenSamplerRejectsInvalidSettings(t *testing.T) {
	event := test.PerfSoftware(perf.PageFaults)
	inherited := event
	inherited.Flags |= perf.Inherit

	scenarios := []struct {
		name   string
		config perf.SamplingConfig
	}{
		{name: "no period", config: perf.SamplingConfig{Event: event}},
		{name: "period exceeds signed kernel range", config: perf.SamplingConfig{Event: event, Period: 1 << 63}},
		{name: "non-power-of-two ring", config: perf.SamplingConfig{Event: event, Period: 1, RingPages: 3}},
		{name: "negative ring", config: perf.SamplingConfig{Event: event, Period: 1, RingPages: -1}},
		{name: "ring exceeds maximum", config: perf.SamplingConfig{Event: event, Period: 1, RingPages: perf.MaxRingPages * 2}},
		{name: "unknown sample bits", config: perf.SamplingConfig{Event: event, Period: 1, Fields: 1 << 63}},
		{name: "inheritance", config: perf.SamplingConfig{Event: inherited, Period: 1}},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			sampler, err := perf.OpenSampler(perf.CurrentThread(), scenario.config)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, sampler)
		})
	}
}

func TestZeroSamplerOwnsNoEvent(t *testing.T) {
	var sampler perf.Sampler

	_, err := sampler.ReadRecord()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, _, err = sampler.TryReadRecord()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = sampler.ID()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, sampler.Enable(), os.ErrInvalid)
	require.ErrorIs(t, sampler.Disable(), os.ErrInvalid)
	require.ErrorIs(t, sampler.SetReadDeadline(time.Time{}), os.ErrInvalid)
	require.ErrorIs(t, sampler.Close(), os.ErrInvalid)
}

func TestSamplerWakesForSoftwareSample(t *testing.T) {
	test.RequirePerf(t)
	test.RequireUnshiftedClock(t, test.MonotonicClockID)
	tid := test.LockThread()

	const fields = perf.SampleIP | perf.SampleTID | perf.SampleTime | perf.SampleID | perf.SampleCPU | perf.SamplePeriod | perf.SampleCallchain
	sampler := test.FaultSampler(t, fields, 0)
	pages := test.PerfFaultPages(t, 1)
	id, err := sampler.ID()
	require.NoError(t, err)
	require.NoError(t, sampler.SetReadDeadline(time.Now().Add(time.Second)))
	waiting := test.StartRead(t, sampler.ReadRecord)

	before := test.ClockNanoseconds(t, test.MonotonicClockID)
	require.NoError(t, sampler.Enable())
	pages.Bytes()[0] = 1
	require.NoError(t, sampler.Disable())
	after := test.ClockNanoseconds(t, test.MonotonicClockID)
	result := test.Receive(t, waiting)
	require.NoError(t, result.Err)

	sample := result.Value.Sample
	require.Equal(t, perf.RecordSample, result.Value.Header.Type)
	require.Equal(t, id, sample.ID)
	require.EqualValues(t, os.Getpid(), sample.PID)
	require.EqualValues(t, tid, sample.TID)
	require.Positive(t, sample.IP)
	require.EqualValues(t, 1, sample.Period)
	require.NotEmpty(t, sample.Callchain)
	require.GreaterOrEqual(t, sample.Time, uint64(before)) //nolint:gosec // Unshifted CLOCK_MONOTONIC is nonnegative.
	require.LessOrEqual(t, sample.Time, uint64(after))     //nolint:gosec // Unshifted CLOCK_MONOTONIC is nonnegative.

	require.NoError(t, sampler.Close())
	require.NotEmpty(t, sample.Callchain)
}

func TestSamplerReadDeadlineInterruptsWait(t *testing.T) {
	test.RequirePerf(t)
	sampler := test.FaultSampler(t, perf.SampleTime, 0)

	waiting := test.StartRead(t, sampler.ReadRecord)
	require.NoError(t, sampler.SetReadDeadline(time.Now()))
	result := test.Receive(t, waiting)
	require.ErrorIs(t, result.Err, os.ErrDeadlineExceeded)
}

func TestSamplerCloseInterruptsReadersAndReleasesDescriptor(t *testing.T) {
	test.RequirePerf(t)
	before := test.PerfDescriptors(t)
	sampler := test.FaultSampler(t, perf.SampleTime, 0)
	require.Len(t, test.PerfDescriptors(t), len(before)+1)

	first := test.StartRead(t, sampler.ReadRecord)
	second := test.StartRead(t, sampler.ReadRecord)
	require.NoError(t, sampler.Close())

	require.ErrorIs(t, test.Receive(t, first).Err, os.ErrClosed)
	require.ErrorIs(t, test.Receive(t, second).Err, os.ErrClosed)
	require.ElementsMatch(t, before, test.PerfDescriptors(t))
	require.ErrorIs(t, sampler.Close(), os.ErrClosed)
}

func TestSamplerCloseRetriesOnlyTheFailedUnmap(t *testing.T) {
	test.RequirePerf(t)
	if !test.SeccompProcess(t) {
		return
	}

	test.RecordChildCoverage(t)

	mappings := test.PerfMappingCount(t)
	descriptors := test.Descriptors(t)
	sampler := test.FaultSampler(t, perf.SampleTime, 1)
	eventFD := test.NewDescriptor(t, descriptors)
	require.Equal(t, mappings+1, test.PerfMappingCount(t))

	test.LockedThread(t, func() {
		test.DenyPerfRingUnmap(t)
		require.ErrorIs(t, sampler.Close(), test.ErrPermissionDenied)
	})
	require.Equal(t, mappings+1, test.PerfMappingCount(t))
	require.Equal(t, descriptors, test.Descriptors(t))
	_, _, err := sampler.TryReadRecord()
	require.ErrorIs(t, err, os.ErrClosed)

	replacement := test.TempFile(t, 0)
	require.Equal(t, eventFD, test.FileDescriptor(t, replacement))
	require.NoError(t, sampler.Close())
	require.Equal(t, mappings, test.PerfMappingCount(t))
	_, err = replacement.Stat()
	require.NoError(t, err)
	require.ErrorIs(t, sampler.Close(), os.ErrClosed)
}

func TestSamplerCloseStopsAnEnabledEventWhenUnmapFails(t *testing.T) {
	test.RequirePerf(t)
	if !test.SeccompProcess(t) {
		return
	}

	test.RecordChildCoverage(t)
	test.LockThread()

	pages := test.PerfFaultPages(t, 2)
	descriptors := test.Descriptors(t)
	sampler := test.FaultSampler(t, perf.SampleTime, 1)
	count := test.ObservePerfCount(t, test.NewDescriptor(t, descriptors))
	require.NoError(t, sampler.Enable())
	pages.Bytes()[0] = 1
	require.Positive(t, count())

	test.LockedThread(t, func() {
		test.DenyPerfRingUnmap(t)
		require.ErrorIs(t, sampler.Close(), test.ErrPermissionDenied)
	})

	stopped := count()
	pages.Bytes()[os.Getpagesize()] = 1
	require.Equal(t, stopped, count(), "an event retained by the ring must stop counting")
}

func TestSamplerDrainsInOrderAcrossRingWrap(t *testing.T) {
	test.RequirePerf(t)
	test.LockThread()

	const batchSize = 16
	const fields = perf.SampleTID | perf.SampleTime | perf.SampleID | perf.SampleCPU
	sampler := test.FaultSampler(t, fields, 1)
	pages := test.PerfFaultPages(t, batchSize)
	_, found, err := sampler.TryReadRecord()
	require.NoError(t, err)
	require.False(t, found)

	ringSize := os.Getpagesize()
	var (
		bytesRead int
		previous  uint64
	)
	for range ringSize/(batchSize*40) + 2 {
		test.SamplePageFaults(t, sampler, pages)
		samples := 0

		for {
			record, found, err := sampler.TryReadRecord()
			require.NoError(t, err)
			if !found {
				break
			}
			require.Equal(t, perf.RecordSample, record.Header.Type)
			require.GreaterOrEqual(t, record.Sample.Time, previous, "ring reads must preserve sample order")
			previous = record.Sample.Time
			bytesRead += int(record.Header.Size)
			samples++
		}
		require.GreaterOrEqual(t, samples, batchSize, "all fault samples should fit before draining")
	}
	require.Greater(t, bytesRead, ringSize, "measure samples across at least one ring wrap")
}

func TestSamplerReportsRingLossAfterDraining(t *testing.T) {
	test.RequirePerf(t)
	test.LockThread()

	const batchSize = 32
	const fields = perf.SampleTID | perf.SampleTime | perf.SampleID | perf.SampleCPU
	sampler := test.FaultSampler(t, fields, 1)
	pages := test.PerfFaultPages(t, batchSize)
	id, err := sampler.ID()
	require.NoError(t, err)

	// Each sample occupies 40 bytes. More samples are produced than can fit,
	// without consuming records in between batches.
	for range os.Getpagesize()/(batchSize*40) + 2 {
		test.SamplePageFaults(t, sampler, pages)
	}
	for {
		_, found, err := sampler.TryReadRecord()
		require.NoError(t, err)
		if !found {
			break
		}
	}

	// The kernel reports the earlier loss when it can next append a record.
	test.SamplePageFaults(t, sampler, pages)
	record, found, err := sampler.TryReadRecord()
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, perf.RecordLost, record.Header.Type)
	require.Equal(t, id, record.Lost.ID)
	require.Positive(t, record.Lost.Count)
}

func TestSamplerNonblockingReadIgnoresDeadline(t *testing.T) {
	test.RequirePerf(t)
	test.LockThread()
	sampler := test.FaultSampler(t, perf.SampleID, 0)
	pages := test.PerfFaultPages(t, 1)

	test.SamplePageFaults(t, sampler, pages)
	require.NoError(t, sampler.SetReadDeadline(time.Now()))
	record, found, err := sampler.TryReadRecord()

	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, perf.RecordSample, record.Header.Type)
}

func TestOpenSamplerPreservesKernelOpenError(t *testing.T) {
	test.RequirePerf(t)

	before := test.PerfDescriptors(t)
	event := test.PerfSoftware(perf.SoftwareEvent(^uint64(0)))
	sampler, err := perf.OpenSampler(perf.CurrentThread(), perf.SamplingConfig{Event: event, Period: 1})

	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, sampler)
	require.ElementsMatch(t, before, test.PerfDescriptors(t))
}

func TestOpenSamplerClosesEventWhenMappingFails(t *testing.T) {
	test.RequirePerf(t)
	if !test.SeccompProcess(t) {
		return
	}

	test.RecordChildCoverage(t)
	test.LockThread()
	before := test.PerfDescriptors(t)
	test.DenyPerfRingMapping(t)
	config := perf.SamplingConfig{Event: test.PerfSoftware(perf.MinorPageFaults), Period: 1, RingPages: 1}

	sampler, err := perf.OpenSampler(perf.CurrentThread(), config)
	require.ErrorIs(t, err, test.ErrNoMemory)
	require.Nil(t, sampler)
	require.ElementsMatch(t, before, test.PerfDescriptors(t))
}

func TestOpenSamplerLeavesNoResourcesWhenPollRegistrationFails(t *testing.T) {
	test.RequirePerf(t)
	const child = "poll-registration-denied"
	if os.Args[len(os.Args)-1] != child {
		ctx, command := test.Command(t, t.Name(), child)
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err())
		require.NoError(t, err, "%s", output)
		return
	}

	test.RecordChildCoverage(t)
	test.RefusePollRegistration(t)
	mappings := test.PerfMappingCount(t)
	descriptors := test.DescriptorCount(t)
	config := perf.SamplingConfig{Event: test.PerfSoftware(perf.MinorPageFaults), Period: 1, RingPages: 1}

	sampler, err := perf.OpenSampler(perf.CurrentThread(), config)
	require.ErrorIs(t, err, os.ErrNoDeadline)
	require.Nil(t, sampler)
	require.Equal(t, descriptors, test.DescriptorCount(t))
	require.Equal(t, mappings, test.PerfMappingCount(t))
}

func TestRegisterSamplerRejectsMismatchedMasks(t *testing.T) {
	config := perf.SamplingConfig{Event: test.PerfSoftware(perf.TaskClock), Period: 1, Fields: perf.SampleInterruptRegisters}
	for _, selection := range []perf.RegisterConfig{{}, {UserVectors: 1, VectorWords: 2}, {InterruptPredicates: 1}, {InterruptVectors: 1, VectorWords: 2, PredicateWords: 1}} {
		sampler, err := perf.OpenRegisterSampler(perf.CurrentThread(), config, selection)
		require.ErrorIs(t, err, os.ErrInvalid)
		require.Nil(t, sampler)
	}
}

func TestRegisterSampling(t *testing.T) {
	test.RequireLinux74(t)
	test.RequirePerf(t)
	config := perf.SamplingConfig{Event: test.PerfSoftware(perf.TaskClock), Period: 1000000, Fields: perf.SampleInterruptRegisters}
	registers := perf.RegisterConfig{InterruptVectors: 0xffff, VectorWords: 2, InterruptPredicates: 0xff, PredicateWords: 1}
	sampler, err := perf.OpenRegisterSampler(perf.CurrentThread(), config, registers)
	if runtime.GOARCH == "arm64" {
		require.ErrorIs(t, err, test.ErrInvalidArgument, "Linux 7.4 has no arm64 SIMD register validator")
	} else {
		require.ErrorIs(t, err, test.ErrNotSupported, "the software PMU cannot supply SIMD state")
	}
	require.Nil(t, sampler, "a smaller attribute retry would silently discard the register request")
}
