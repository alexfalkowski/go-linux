//go:build linux

package perf_test

import (
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/perf"
	"github.com/stretchr/testify/require"
)

func TestOpenGroupRejectsInvalidMembers(t *testing.T) {
	clock := test.PerfSoftware(perf.TaskClock)
	scenarios := []struct {
		name    string
		members []perf.Config
	}{
		{name: "missing event", members: []perf.Config{{}}},
		{name: "pinned sibling", members: []perf.Config{{Event: clock.Event, Flags: perf.Pinned}}},
		{name: "mismatched inheritance", members: []perf.Config{{Event: clock.Event, Flags: perf.Inherit}}},
		{name: "too many events", members: make([]perf.Config, perf.MaxGroupEvents)},
	}
	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			group, err := perf.OpenGroup(perf.CurrentThread(), clock, scenario.members...)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, group)
		})
	}
}

func TestZeroGroupOwnsNoEvents(t *testing.T) {
	var group perf.Group

	_, err := group.Read()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = group.IDs()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, group.Enable(), os.ErrInvalid)
	require.ErrorIs(t, group.Disable(), os.ErrInvalid)
	require.ErrorIs(t, group.Reset(), os.ErrInvalid)
	require.ErrorIs(t, group.Close(), os.ErrInvalid)
}

func TestGroupMeasuresAndResetsCountersTogether(t *testing.T) {
	test.RequirePerf(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	memory, err := mmap.Anonymous(os.Getpagesize(), mmap.Options{Protection: mmap.Write})
	require.NoError(t, err)
	test.Cleanup(t, memory)
	group, err := perf.OpenGroup(perf.CurrentThread(), test.PerfSoftware(perf.TaskClock), test.PerfSoftware(perf.PageFaults))
	require.NoError(t, err)
	test.Cleanup(t, group)

	ids, err := group.IDs()
	require.NoError(t, err)
	require.Len(t, ids, 2)
	initial, err := group.Read()
	require.NoError(t, err)
	require.Equal(t, perf.GroupReading{Counts: []perf.Count{{ID: ids[0]}, {ID: ids[1]}}}, initial)

	require.NoError(t, group.Enable())
	memory.Bytes()[0] = 1
	require.NoError(t, group.Disable())

	measured, err := group.Read()
	require.NoError(t, err)
	require.Len(t, measured.Counts, 2)
	require.Equal(t, ids[0], measured.Counts[0].ID)
	require.Equal(t, ids[1], measured.Counts[1].ID)
	require.Positive(t, measured.Counts[0].Value, "task clock")
	require.Positive(t, measured.Counts[1].Value, "page faults")
	require.Positive(t, measured.TimeRunning)
	require.GreaterOrEqual(t, measured.TimeEnabled, measured.TimeRunning)

	require.NoError(t, group.Reset())
	reset, err := group.Read()
	require.NoError(t, err)
	initial.TimeEnabled = measured.TimeEnabled
	initial.TimeRunning = measured.TimeRunning
	require.Equal(t, initial, reset)
}

func TestGroupResumesBothTaskClocksForTheSameInterval(t *testing.T) {
	test.RequirePerf(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	clock := test.PerfSoftware(perf.TaskClock)
	group, err := perf.OpenGroup(perf.CurrentThread(), clock, clock)
	require.NoError(t, err)
	test.Cleanup(t, group)

	var previous uint64
	for range 2 {
		require.NoError(t, group.Enable())
		require.NoError(t, group.Disable())

		reading, err := group.Read()
		require.NoError(t, err)
		require.Len(t, reading.Counts, 2)
		leader, sibling := reading.Counts[0].Value, reading.Counts[1].Value
		require.Greater(t, leader, previous)
		require.Equal(t, leader, sibling)
		previous = leader
	}
}

func TestGroupOwnsEveryKernelEvent(t *testing.T) {
	test.RequirePerf(t)
	require.Empty(t, test.PerfDescriptors(t))

	group, err := perf.OpenGroup(perf.CurrentThread(), test.PerfSoftware(perf.TaskClock), test.PerfSoftware(perf.PageFaults))
	require.NoError(t, err)
	test.Cleanup(t, group)

	descriptors := test.PerfDescriptors(t)
	require.Len(t, descriptors, 2)
	ids, err := group.IDs()
	require.NoError(t, err)
	require.ElementsMatch(t, []uint64{test.PerfDescriptorID(t, descriptors[0]), test.PerfDescriptorID(t, descriptors[1])}, ids)
	for _, descriptor := range descriptors {
		test.CloseOnExec(t, descriptor)
	}

	require.NoError(t, group.Close())
	require.Empty(t, test.PerfDescriptors(t))
	_, err = group.IDs()
	require.ErrorIs(t, err, os.ErrClosed)
	require.ErrorIs(t, group.Close(), os.ErrClosed)
}

func TestGroupOpenFailureClosesStagedEvents(t *testing.T) {
	test.RequirePerf(t)
	before := test.PerfDescriptors(t)
	unavailable := test.PerfSoftware(perf.SoftwareEvent(^uint64(0)))

	group, err := perf.OpenGroup(perf.CurrentThread(), test.PerfSoftware(perf.TaskClock), test.PerfSoftware(perf.PageFaults), unavailable)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, group)
	require.ElementsMatch(t, before, test.PerfDescriptors(t))
}

func TestGroupInheritsChildWork(t *testing.T) {
	const marker = "perf-faulting-child"
	const pages = 512
	if os.Args[len(os.Args)-1] == marker {
		for range pages {
			memory, err := mmap.Anonymous(os.Getpagesize(), mmap.Options{Mode: mmap.Shared, Protection: mmap.Write})
			require.NoError(t, err)
			test.Cleanup(t, memory)
			memory.Bytes()[0] = 1
		}
		return
	}

	test.RequirePerf(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	clock := test.PerfSoftware(perf.TaskClock)
	clock.Flags |= perf.Inherit
	faults := test.PerfSoftware(perf.PageFaults)
	faults.Flags |= perf.Inherit
	group, err := perf.OpenGroup(perf.CurrentThread(), clock, faults)
	require.NoError(t, err)
	test.Cleanup(t, group)
	ctx, command := test.Command(t, t.Name(), "-test.v", "--", marker)

	require.NoError(t, group.Enable())
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "inherited workload exceeded its time bound")
	require.NoError(t, err, "%s", output)
	require.NoError(t, group.Disable())

	reading, err := group.Read()
	require.NoError(t, err)
	require.Len(t, reading.Counts, 2)
	require.GreaterOrEqual(t, reading.Counts[1].Value, uint64(pages))
}
