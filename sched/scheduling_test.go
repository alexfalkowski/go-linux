//go:build linux

package sched_test

import (
	"errors"
	"math"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
)

// Any ordinary time-sharing thread can lower its CPU priority to this nice value.
const lowestPriorityNice = 19

func TestSchedulingReportsCallingThreadPolicy(t *testing.T) {
	thread := test.LockThread()

	got, err := sched.Scheduling()
	require.NoError(t, err)

	require.Equal(t, sched.AttributesV1, got.Size)
	require.EqualValues(t, test.ThreadSchedulingPolicy(t, thread), got.Policy)
	require.EqualValues(t, test.ThreadNice(t, thread), got.Nice)
}

func TestSetSchedulingAppliesBatchAndIdle(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	thread := test.LockThread()
	require.NoError(t, sched.SetScheduling(sched.Attributes{
		Policy: sched.Batch, Nice: lowestPriorityNice, Size: sched.AttributesV0,
	}))
	require.EqualValues(t, sched.Batch, test.ThreadSchedulingPolicy(t, thread))
	require.Equal(t, lowestPriorityNice, test.ThreadNice(t, thread))

	require.NoError(t, sched.SetScheduling(sched.Attributes{Policy: sched.Idle}))

	got, err := sched.Scheduling()
	require.NoError(t, err)
	require.Equal(t, sched.Idle, got.Policy)
	require.EqualValues(t, sched.Idle, test.ThreadSchedulingPolicy(t, thread))
}

func TestSetThreadSchedulingChangesOnlyTarget(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	target := sched.ThreadID(test.LockThread())

	test.LockedThread(t, func() {
		caller := sched.CurrentThreadID()
		before := test.ThreadSchedulingPolicy(t, int(caller))

		require.NoError(t, target.SetScheduling(sched.Attributes{Policy: sched.Batch, Nice: lowestPriorityNice}))

		got, err := target.Scheduling()
		require.NoError(t, err)
		require.Equal(t, sched.Batch, got.Policy)
		require.EqualValues(t, lowestPriorityNice, got.Nice)
		require.Equal(t, lowestPriorityNice, test.ThreadNice(t, int(target)))
		require.Equal(t, before, test.ThreadSchedulingPolicy(t, int(caller)))
	})
}

func TestSetSchedulingAppliesAndResetsUtilizationClamps(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	test.LockThread()
	initial, err := sched.Scheduling()
	require.NoError(t, err)

	err = sched.SetScheduling(sched.Attributes{
		Nice: initial.Nice, Flags: sched.SetUtilMin | sched.SetUtilMax, UtilMin: 128, UtilMax: 640,
	})
	if errors.Is(err, test.ErrNotSupported) {
		t.Skip(test.UtilizationClampPrerequisite)
	}
	require.NoError(t, err)
	got, err := sched.Scheduling()
	require.NoError(t, err)
	require.EqualValues(t, 128, got.UtilMin)
	require.EqualValues(t, 640, got.UtilMax)

	require.NoError(t, sched.SetScheduling(sched.Attributes{
		Nice: initial.Nice, Flags: sched.SetUtilMin, UtilMin: sched.ResetUtilization,
	}))
	got, err = sched.Scheduling()
	require.NoError(t, err)
	require.Zero(t, got.UtilMin)
	require.EqualValues(t, 640, got.UtilMax)
}

func TestSchedulingInheritsNormalNiceAndClearsResetOnFork(t *testing.T) {
	const inherited = "scheduling-inherited"
	if os.Args[len(os.Args)-1] == inherited {
		thread := test.LockThread()
		got, err := sched.Scheduling()
		require.NoError(t, err)
		require.Equal(t, sched.Normal, got.Policy)
		require.EqualValues(t, lowestPriorityNice, got.Nice)
		require.Zero(t, got.Flags&sched.ResetOnFork)
		require.Equal(t, lowestPriorityNice, test.ThreadNice(t, thread))
		return
	}
	if !test.SchedulingProcess(t) {
		return
	}

	test.LockThread()
	require.NoError(t, sched.SetScheduling(sched.Attributes{Nice: lowestPriorityNice, Flags: sched.ResetOnFork}))
	parent, err := sched.Scheduling()
	require.NoError(t, err)
	require.NotZero(t, parent.Flags&sched.ResetOnFork)

	ctx, command := test.Command(t, t.Name(), "--", inherited)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", output)
}

func TestSchedulingPreservesKernelDenial(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	thread := test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	before := test.ThreadSchedulingPolicy(t, thread)

	err := sched.SetScheduling(sched.Attributes{
		Policy: sched.Deadline, Runtime: time.Millisecond, Deadline: 10 * time.Millisecond,
	})

	require.ErrorIs(t, err, test.ErrOperationNotPermitted)
	require.Equal(t, before, test.ThreadSchedulingPolicy(t, thread))
}

func TestSetSchedulingRejectsInvalidAttributes(t *testing.T) {
	for _, scenario := range []struct {
		name string
		attr sched.Attributes
	}{
		{name: "external policy", attr: sched.Attributes{Policy: sched.Ext}},
		{name: "unknown flag", attr: sched.Attributes{Flags: 1 << 63}},
		{name: "unknown ABI size", attr: sched.Attributes{Size: 52}},
		{name: "v0 clamp", attr: sched.Attributes{Size: sched.AttributesV0, Flags: sched.SetUtilMax}},
		{name: "unrepresentable clamp", attr: sched.Attributes{Flags: sched.SetUtilMin, UtilMin: 1025}},
		{name: "inverted clamps", attr: sched.Attributes{Flags: sched.SetUtilMin | sched.SetUtilMax, UtilMin: 640, UtilMax: 128}},
		{name: "nice range", attr: sched.Attributes{Nice: 20}},
		{name: "priority on normal", attr: sched.Attributes{Priority: 1}},
		{name: "priority missing on fifo", attr: sched.Attributes{Policy: sched.FIFO}},
		{name: "runtime exceeds deadline", attr: sched.Attributes{Policy: sched.Deadline, Runtime: time.Second, Deadline: time.Millisecond}},
		{name: "period below deadline", attr: sched.Attributes{Policy: sched.Deadline, Runtime: time.Millisecond, Deadline: time.Second, Period: 10 * time.Millisecond}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			// An otherwise valid request against this ID reaches Linux and returns ESRCH.
			const missing sched.ThreadID = math.MaxInt32
			require.ErrorIs(t, missing.SetScheduling(scenario.attr), os.ErrInvalid)
		})
	}
}

func TestSchedulingPreservesMissingThreadError(t *testing.T) {
	const missing sched.ThreadID = math.MaxInt32
	got, err := missing.Scheduling()
	require.ErrorIs(t, err, test.ErrNoProcess)
	require.Zero(t, got)

	require.ErrorIs(t, missing.SetScheduling(sched.Attributes{}), test.ErrNoProcess)
}

func TestSchedulingRejectsAnExplicitZeroThreadID(t *testing.T) {
	const thread sched.ThreadID = 0
	got, err := thread.Scheduling()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, got)

	require.ErrorIs(t, thread.SetScheduling(sched.Attributes{}), os.ErrInvalid)
}

func TestSetSchedulingAppliesRealtimePriority(t *testing.T) {
	test.RequireRealtimeScheduling(t)
	if !test.SchedulingProcess(t) {
		return
	}

	test.LimitRealtimeCPU(t)
	thread := test.LockThread()

	for _, policy := range []sched.Policy{sched.FIFO, sched.RoundRobin} {
		require.NoError(t, sched.SetScheduling(sched.Attributes{Policy: policy, Priority: 1, Flags: sched.ResetOnFork}))

		got, err := sched.Scheduling()
		restoreErr := sched.SetScheduling(sched.Attributes{})
		require.NoError(t, restoreErr)
		require.NoError(t, err)
		require.Equal(t, policy, got.Policy)
		require.EqualValues(t, 1, got.Priority)
		require.NotZero(t, got.Flags&sched.ResetOnFork)
		require.EqualValues(t, sched.Normal, test.ThreadSchedulingPolicy(t, thread))
	}
}

func TestSetSchedulingReservesDeadlineBudget(t *testing.T) {
	test.RequireRealtimeScheduling(t)
	if !test.SchedulingProcess(t) {
		return
	}

	test.LimitRealtimeCPU(t)
	thread := test.LockThread()
	want := sched.Attributes{
		Policy: sched.Deadline, Flags: sched.ResetOnFork | sched.Reclaim,
		Runtime: 2 * time.Millisecond, Deadline: 20 * time.Millisecond, Period: 100 * time.Millisecond,
	}

	require.NoError(t, sched.SetScheduling(want))
	got, err := sched.Scheduling()
	restoreErr := sched.SetScheduling(sched.Attributes{})

	require.NoError(t, restoreErr)
	require.NoError(t, err)
	require.Equal(t, want.Policy, got.Policy)
	require.Equal(t, want.Runtime, got.Runtime)
	require.Equal(t, want.Deadline, got.Deadline)
	require.Equal(t, want.Period, got.Period)
	require.NotZero(t, got.Flags&sched.ResetOnFork)
	require.EqualValues(t, sched.Normal, test.ThreadSchedulingPolicy(t, thread))
}
