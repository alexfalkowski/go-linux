//go:build linux

package cgroup_test

import (
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestPIDsPeakRetainsDescendantTaskCountAfterExit(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.PIDs}, nil))
	leaf := test.CgroupChild(t, parent, "leaf")
	worker, input := test.Child(t)
	require.Zero(t, test.Value(t, parent.PIDsPeak))

	require.NoError(t, leaf.AddProcess(worker.Pid))
	tasks := test.Value(t, leaf.PIDsCurrent)
	require.Greater(t, tasks, uint64(1), "one multithreaded process must count as multiple tasks")

	_, err := input.Write([]byte{0})
	require.NoError(t, err)
	state, err := worker.Wait()
	require.NoError(t, err)
	require.True(t, state.Success())

	require.Zero(t, test.Value(t, parent.PIDsCurrent))
	require.GreaterOrEqual(t, test.Value(t, parent.PIDsPeak), tasks)
}

func TestPIDsEventsAttributeAncestorLimitUnderMountPolicy(t *testing.T) {
	parent, path := test.DelegatedCgroupWithPath(t)
	eventsAreLocal := test.CgroupPIDsEventsAreLocal(t, path)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.PIDs}, nil))
	limited := test.CgroupChild(t, parent, "limited")
	require.NoError(t, limited.SetControllers([]cgroup.Controller{cgroup.PIDs}, nil))
	require.NoError(t, limited.SetPIDsMax(0))
	leaf := test.CgroupChild(t, limited, "leaf")
	ctx, command, input := test.StartCgroupForkWorkload(t)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	err = command.Wait()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.True(t, exit.Exited(), "the shell must exit after the refused fork")
	require.NoError(t, ctx.Err())

	parentEvents := test.Value(t, parent.PIDsEvents)
	limitedEvents := test.Value(t, limited.PIDsEvents)
	limitedLocal := test.Value(t, limited.PIDsEventsLocal)
	leafEvents := test.Value(t, leaf.PIDsEvents)
	leafLocal := test.Value(t, leaf.PIDsEventsLocal)
	require.Subset(t, test.Value(t, parent.PIDsEventsLocal), map[string]uint64{"max": 0})
	if eventsAreLocal {
		require.Positive(t, leafLocal["max"], "legacy events charge the group attempting the fork")
		require.Subset(t, leafEvents, map[string]uint64{"max": leafLocal["max"]})
		require.Subset(t, limitedLocal, map[string]uint64{"max": 0})
		require.Subset(t, limitedEvents, map[string]uint64{"max": 0})
		require.Subset(t, parentEvents, map[string]uint64{"max": 0})
		return
	}

	require.Positive(t, limitedLocal["max"], "the local hit belongs to the group whose limit refused the fork")
	require.Subset(t, limitedEvents, map[string]uint64{"max": limitedLocal["max"]})
	require.Subset(t, parentEvents, map[string]uint64{"max": limitedLocal["max"]})
	require.Subset(t, leafEvents, map[string]uint64{"max": 0})
	require.Subset(t, leafLocal, map[string]uint64{"max": 0})
}

func TestPIDsObservationsReportUnavailableController(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "leaf")

	peak, err := leaf.PIDsPeak()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Zero(t, peak)
	events, err := leaf.PIDsEventsLocal()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Nil(t, events)
}

func TestPIDsObservationsReportLifetimeErrors(t *testing.T) {
	closed := test.CurrentCgroup(t)
	require.NoError(t, closed.Close())

	for _, fixture := range []struct {
		group *cgroup.Group
		err   error
		name  string
	}{
		{group: &cgroup.Group{}, err: os.ErrInvalid, name: "zero"},
		{group: closed, err: os.ErrClosed, name: "closed"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			_, err := fixture.group.PIDsPeak()
			require.ErrorIs(t, err, fixture.err)
			_, err = fixture.group.PIDsEventsLocal()
			require.ErrorIs(t, err, fixture.err)
		})
	}
}
