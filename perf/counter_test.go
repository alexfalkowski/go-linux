//go:build linux

package perf_test

import (
	"errors"
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/perf"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
)

func TestOpenRejectsInvalidConfiguration(t *testing.T) {
	clock := test.PerfSoftware(perf.TaskClock)
	scenarios := []struct {
		name   string
		target perf.Target
		config perf.Config
	}{
		{name: "negative thread", target: perf.Thread(-1), config: clock},
		{name: "negative CPU", target: perf.CPU(-1), config: clock},
		{name: "negative CPU filter", target: perf.CurrentThread().OnCPU(-1), config: clock},
		{name: "missing event"},
		{name: "unknown flags", config: perf.Config{Event: clock.Event, Flags: 1 << 63}},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			counter, err := perf.Open(scenario.target, scenario.config)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, counter)
		})
	}
}

func TestZeroCounterOwnsNoEvent(t *testing.T) {
	var counter perf.Counter

	_, err := counter.Read()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = counter.ID()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, counter.Enable(), os.ErrInvalid)
	require.ErrorIs(t, counter.Disable(), os.ErrInvalid)
	require.ErrorIs(t, counter.Reset(), os.ErrInvalid)
	require.ErrorIs(t, counter.Close(), os.ErrInvalid)
}

func TestCounterMeasuresFaultsOnNumericThread(t *testing.T) {
	test.RequirePerf(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	memory, err := mmap.Anonymous(os.Getpagesize(), mmap.Options{Protection: mmap.Write})
	require.NoError(t, err)
	test.Cleanup(t, memory)
	target := perf.Thread(int(sched.CurrentThreadID()))
	var counter *perf.Counter
	test.LockedThread(t, func() {
		counter, err = perf.Open(target, test.PerfSoftware(perf.PageFaults))
	})
	require.NoError(t, err)
	test.Cleanup(t, counter)

	id, err := counter.ID()
	require.NoError(t, err)
	initial, err := counter.Read()
	require.NoError(t, err)
	require.Equal(t, perf.Reading{Count: perf.Count{ID: id}}, initial)

	require.NoError(t, counter.Enable())
	memory.Bytes()[0] = 1
	require.NoError(t, counter.Disable())

	measured, err := counter.Read()
	require.NoError(t, err)
	require.Equal(t, id, measured.Count.ID)
	require.Positive(t, measured.Count.Value)
	require.Positive(t, measured.TimeRunning)
	require.GreaterOrEqual(t, measured.TimeEnabled, measured.TimeRunning)

	require.NoError(t, counter.Reset())
	reset, err := counter.Read()
	require.NoError(t, err)
	measured.Count.Value = 0
	require.Equal(t, measured, reset)
}

func TestCounterReadConcurrentWithClose(t *testing.T) {
	test.RequirePerf(t)
	counter, err := perf.Open(perf.CurrentThread(), test.PerfSoftware(perf.TaskClock))
	require.NoError(t, err)
	test.Cleanup(t, counter)

	ready := make(chan struct{})
	results := make(chan error, 1)
	go func() {
		close(ready)
		for range 128 {
			if _, err := counter.Read(); err != nil && !errors.Is(err, os.ErrClosed) {
				results <- err
				return
			}
		}
		results <- nil
	}()
	test.Receive(t, ready)
	require.NoError(t, counter.Close())
	require.NoError(t, test.Receive(t, results))

	_, err = counter.Read()
	require.ErrorIs(t, err, os.ErrClosed)
}

func TestCounterMeasuresTaskOnSelectedCPU(t *testing.T) {
	const marker = "perf-thread-cpu"
	if os.Args[len(os.Args)-1] != marker {
		test.RequirePerf(t)
		ctx, command := test.Command(t, t.Name(), "-test.v", "--", marker)
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err(), "CPU measurement exceeded its time bound")
		require.NoError(t, err, "%s", output)
		return
	}

	test.RecordChildCoverage(t)
	test.LockThread()
	allowed, err := sched.Affinity()
	require.NoError(t, err)
	cpus := allowed.CPUs()
	require.NotEmpty(t, cpus)
	cpu := cpus[0]
	selected, err := sched.NewCPUSet(cpu)
	require.NoError(t, err)
	require.NoError(t, sched.SetAffinity(selected))

	for _, monitoredCPU := range cpus[:min(len(cpus), 2)] {
		memory, err := mmap.Anonymous(os.Getpagesize(), mmap.Options{Protection: mmap.Write})
		require.NoError(t, err)
		test.Cleanup(t, memory)
		target := perf.CurrentThread().OnCPU(monitoredCPU)
		counter, err := perf.Open(target, test.PerfSoftware(perf.PageFaults))
		require.NoError(t, err)
		test.Cleanup(t, counter)

		require.NoError(t, counter.Enable())
		memory.Bytes()[0] = 1
		require.NoError(t, counter.Disable())

		reading, err := counter.Read()
		require.NoError(t, err)
		if monitoredCPU == cpu {
			require.Positive(t, reading.Count.Value, "count work on the selected CPU")
		} else {
			require.Zero(t, reading.Count.Value, "exclude work on another CPU")
		}
	}
}

func TestWholeCPUCounterPreservesKernelAccessDecision(t *testing.T) {
	test.RequirePerf(t)
	allowed, err := sched.Affinity()
	require.NoError(t, err)
	cpus := allowed.CPUs()
	require.NotEmpty(t, cpus)
	cpu := cpus[0]
	nativeErr := test.OpenNativeCPUCounter(t, cpu)

	counter, err := perf.Open(perf.CPU(cpu), test.PerfSoftware(perf.CPUClock))
	if nativeErr != nil {
		require.ErrorIs(t, err, nativeErr)
		require.Nil(t, counter)
		return
	}
	require.NoError(t, err)
	test.Cleanup(t, counter)

	reading, err := counter.Read()
	require.NoError(t, err)
	require.Zero(t, reading.Count.Value)
	require.Zero(t, reading.TimeRunning)
}
