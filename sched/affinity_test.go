//go:build linux

package sched_test

import (
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
)

func TestAffinityMatchesKernelMask(t *testing.T) {
	thread := test.LockThread()

	set, err := sched.Affinity()
	require.NoError(t, err)

	require.Equal(t, sched.ThreadID(thread), sched.CurrentThreadID())
	require.Equal(t, test.ThreadAffinity(t, thread), set.CPUs())
}

func TestSetAffinityKeepsOnlyEligibleCPUs(t *testing.T) {
	if !test.AffinityProcess(t, 1) {
		return
	}

	thread := test.LockThread()
	allowed := test.ThreadAffinity(t, thread)
	require.NotEmpty(t, allowed)
	initial, err := sched.NewCPUSet(allowed[0])
	require.NoError(t, err)
	require.NoError(t, sched.SetAffinity(initial))
	require.Equal(t, initial.CPUs(), test.ThreadAffinity(t, thread))

	eligible := allowed[:min(2, len(allowed))]
	ids := append([]int{test.UnavailableAffinityCPU}, eligible...)
	request, err := sched.NewCPUSet(ids...)
	require.NoError(t, err)

	require.NoError(t, sched.SetAffinity(request))

	require.Equal(t, eligible, test.ThreadAffinity(t, thread))
}

func TestSetAffinityCPUsValidatesBeforeApplying(t *testing.T) {
	if !test.AffinityProcess(t, 2) {
		return
	}

	thread := test.LockThread()
	allowed := test.ThreadAffinity(t, thread)
	require.GreaterOrEqual(t, len(allowed), 2)
	require.NoError(t, sched.SetAffinityCPUs(allowed[0]))
	require.Equal(t, allowed[:1], test.ThreadAffinity(t, thread))

	require.ErrorIs(t, sched.SetAffinityCPUs(allowed[1], -1), os.ErrInvalid)
	require.Equal(t, allowed[:1], test.ThreadAffinity(t, thread))

	require.NoError(t, sched.SetAffinityCPUs(allowed[1], allowed[0], allowed[1]))
	require.Equal(t, allowed[:2], test.ThreadAffinity(t, thread))
}

func TestSetThreadAffinityLeavesCallerUnchanged(t *testing.T) {
	if !test.AffinityProcess(t, 2) {
		return
	}

	target := test.LockThread()
	thread := sched.ThreadID(target)
	allowed := test.ThreadAffinity(t, target)
	require.GreaterOrEqual(t, len(allowed), 2)
	cpu := allowed[0]
	request, err := sched.NewCPUSet(cpu)
	require.NoError(t, err)

	test.LockedThread(t, func() {
		caller := sched.CurrentThreadID()
		require.NotEqual(t, thread, caller)
		before := test.ThreadAffinity(t, int(caller))

		require.NoError(t, thread.SetAffinity(request))

		effective, err := thread.Affinity()
		require.NoError(t, err)
		require.Equal(t, []int{cpu}, effective.CPUs())
		require.Equal(t, []int{cpu}, test.ThreadAffinity(t, target))
		require.Equal(t, before, test.ThreadAffinity(t, int(caller)))
	})
}

func TestSetAffinityRejectsRequestsWithNoEligibleCPU(t *testing.T) {
	if !test.AffinityProcess(t, 1) {
		return
	}

	target := test.LockThread()
	thread := sched.ThreadID(target)
	allowed := test.ThreadAffinity(t, target)
	unavailable, err := sched.NewCPUSet(test.UnavailableAffinityCPU)
	require.NoError(t, err)

	for _, request := range []struct {
		name string
		set  sched.CPUSet
	}{
		{name: "empty"},
		{name: "unavailable CPU", set: unavailable},
	} {
		t.Run(request.name, func(t *testing.T) {
			require.ErrorIs(t, thread.SetAffinity(request.set), test.ErrInvalidArgument)
			require.Equal(t, allowed, test.ThreadAffinity(t, target))
		})
	}
}

func TestAffinityRejectsInvalidThreadIDs(t *testing.T) {
	ids := []sched.ThreadID{0, -1}
	if math.MaxInt > math.MaxInt32 {
		ids = append(ids, math.MaxInt)
	}

	for _, thread := range ids {
		set, err := thread.Affinity()
		require.ErrorIs(t, err, os.ErrInvalid, "TID %d", thread)
		require.Zero(t, set)

		require.ErrorIs(t, thread.SetAffinity(sched.CPUSet{}), os.ErrInvalid, "TID %d", thread)
	}
}

func TestAffinityPreservesMissingThreadError(t *testing.T) {
	const thread sched.ThreadID = math.MaxInt32
	allowed, err := sched.Affinity()
	require.NoError(t, err)

	set, err := thread.Affinity()
	require.ErrorIs(t, err, test.ErrNoProcess)
	require.Zero(t, set)

	require.ErrorIs(t, thread.SetAffinity(allowed), test.ErrNoProcess)
}
