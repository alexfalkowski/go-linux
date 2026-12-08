//go:build linux

package sched_test

import (
	"fmt"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
)

func TestSetIOPriorityConfiguresAndResetsCallingThread(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	thread := test.LockThread()
	want := sched.IOPriority{Class: sched.IOBestEffort, Level: 6, Hint: 2}

	require.NoError(t, sched.SetIOPriority(want))

	got, err := sched.GetIOPriority()
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, test.NativeIOBestEffort6Hint2, test.ThreadIOPriority(t, thread))

	require.NoError(t, sched.SetIOPriority(sched.IOPriority{}))

	got, err = sched.GetIOPriority()
	require.NoError(t, err)
	require.Zero(t, got)
	require.Zero(t, test.ThreadIOPriority(t, thread))
}

func TestSetProcessGroupIOPriorityTargetsMemberThreads(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	member := sched.ThreadID(test.LockThread())
	group := sched.ProcessGroupID(os.Getpid())
	want := sched.IOPriority{Class: sched.IOIdle}

	test.LockedThread(t, func() {
		caller := sched.CurrentThreadID()
		require.NotEqual(t, member, caller)

		require.NoError(t, group.SetIOPriority(want))

		require.Equal(t, test.NativeIOIdle, test.ThreadIOPriority(t, int(member)))
		require.Equal(t, test.NativeIOIdle, test.ThreadIOPriority(t, int(caller)))
	})
}

func TestProcessGroupIOPriorityReturnsBestMemberPriority(t *testing.T) {
	const member = "scheduling-group-member"
	want := sched.IOPriority{Class: sched.IOBestEffort, Level: 2}
	if os.Args[len(os.Args)-1] == member {
		test.LockThread()
		require.NoError(t, sched.SetIOPriority(want))
		_, err := fmt.Fprint(os.Stdout, "r")
		require.NoError(t, err)
		require.Equal(t, byte('q'), test.ChildMarker(t, os.Stdin))
		return
	}
	if !test.SchedulingProcess(t) {
		return
	}

	test.LockThread()
	group := sched.ProcessGroupID(os.Getpid())
	require.NoError(t, group.SetIOPriority(sched.IOPriority{Class: sched.IOIdle}))
	input, trigger := test.Pipe(t)
	ctx, command := test.Command(t, t.Name(), "--", member)
	command.Stdin = input
	output := test.CaptureCommand(t, command)
	require.Equal(t, byte('r'), test.ChildMarker(t, output))

	got, err := group.GetIOPriority()
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, test.NativeIOIdle, test.ThreadIOPriority(t, os.Getpid()))

	_, err = trigger.Write([]byte{'q'})
	require.NoError(t, err)
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())
}

func TestSetThreadIOPriorityTargetsExplicitThread(t *testing.T) {
	if !test.SchedulingProcess(t) {
		return
	}

	member := sched.ThreadID(test.LockThread())
	want := sched.IOPriority{Class: sched.IOBestEffort, Level: 2}

	test.LockedThread(t, func() {
		caller := int(sched.CurrentThreadID())
		before := test.ThreadIOPriority(t, caller)

		require.NoError(t, member.SetIOPriority(want))

		got, err := member.GetIOPriority()
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.Equal(t, test.NativeIOBestEffort2, test.ThreadIOPriority(t, int(member)))
		require.Equal(t, before, test.ThreadIOPriority(t, caller))
	})
}

func TestSetIOPriorityAppliesRealtimeClass(t *testing.T) {
	test.RequireRealtimeScheduling(t)
	if !test.SchedulingProcess(t) {
		return
	}

	thread := test.LockThread()
	want := sched.IOPriority{Class: sched.IORealTime, Level: 3}

	require.NoError(t, sched.SetIOPriority(want))

	got, err := sched.GetIOPriority()
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, test.NativeIORealTime3, test.ThreadIOPriority(t, thread))
}

func TestIOPriorityPreservesMissingTargetError(t *testing.T) {
	const missing sched.ThreadID = math.MaxInt32
	const missingGroup sched.ProcessGroupID = math.MaxInt32
	got, err := missing.GetIOPriority()
	require.ErrorIs(t, err, test.ErrNoProcess)
	require.Zero(t, got)
	require.ErrorIs(t, missing.SetIOPriority(sched.IOPriority{}), test.ErrNoProcess)

	got, err = missingGroup.GetIOPriority()
	require.ErrorIs(t, err, test.ErrNoProcess)
	require.Zero(t, got)
	require.ErrorIs(t, missingGroup.SetIOPriority(sched.IOPriority{}), test.ErrNoProcess)
}

func TestIOPriorityRejectsAnExplicitZeroTarget(t *testing.T) {
	const thread sched.ThreadID = 0
	const group sched.ProcessGroupID = 0
	got, err := thread.GetIOPriority()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, got)
	require.ErrorIs(t, thread.SetIOPriority(sched.IOPriority{}), os.ErrInvalid)

	got, err = group.GetIOPriority()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, got)
	require.ErrorIs(t, group.SetIOPriority(sched.IOPriority{}), os.ErrInvalid)
}

func TestSetIOPriorityRejectsOutOfDomainValues(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		priority sched.IOPriority
	}{
		{name: "unknown class", priority: sched.IOPriority{Class: 4}},
		{name: "level too high", priority: sched.IOPriority{Class: sched.IOBestEffort, Level: 8}},
		{name: "hint too high", priority: sched.IOPriority{Class: sched.IOBestEffort, Hint: 1024}},
		{name: "idle level", priority: sched.IOPriority{Class: sched.IOIdle, Level: 1}},
		{name: "default with hint", priority: sched.IOPriority{Hint: 1}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const missing sched.ThreadID = math.MaxInt32
			require.ErrorIs(t, missing.SetIOPriority(scenario.priority), os.ErrInvalid)
		})
	}
}
