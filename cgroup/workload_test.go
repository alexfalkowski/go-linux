//go:build linux

package cgroup_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestFreezePausesDescendantUntilThaw(t *testing.T) {
	delegation := test.DelegatedCgroup(t)
	group := test.CgroupChild(t, delegation, "workload")
	leaf := test.CgroupChild(t, group, "leaf")
	requester, err := delegation.Open("workload")
	require.NoError(t, err)
	test.Cleanup(t, requester)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-c", `printf 'R'; read -r request; printf 'A'`)
	input, err := command.StdinPipe()
	require.NoError(t, err)
	test.Cleanup(t, input)
	output := test.CaptureCommand(t, command)
	require.Equal(t, byte('R'), test.ChildMarker(t, output))
	require.NoError(t, leaf.AddProcess(command.Process.Pid))
	watcher := test.CgroupWatcher(t, group)

	require.NoError(t, requester.Freeze())
	t.Cleanup(func() {
		require.NoError(t, group.Thaw())
	})
	require.NoError(t, requester.Close())
	require.True(t, test.Value(t, group.FreezeRequested))

	var event cgroup.Event
	for !event.Frozen {
		event = test.Value(t, watcher.Read)
	}
	require.True(t, event.Populated)
	require.False(t, test.Value(t, leaf.FreezeRequested))
	require.True(t, test.Value(t, leaf.Events).Frozen)

	_, err = io.WriteString(input, "run\n")
	require.NoError(t, err)
	require.NoError(t, output.SetReadDeadline(time.Now().Add(100*time.Millisecond)))
	var reply [1]byte
	_, err = io.ReadFull(output, reply[:])
	require.ErrorIs(t, err, os.ErrDeadlineExceeded, "the frozen worker must stay alive without acknowledging the request")

	require.NoError(t, group.Thaw())
	require.NoError(t, output.SetReadDeadline(time.Now().Add(5*time.Second)))

	require.Equal(t, byte('A'), test.ChildMarker(t, output))
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())
	require.False(t, test.Value(t, group.FreezeRequested))
	require.False(t, test.Value(t, leaf.Events).Frozen)
}

func TestThawLeavesAncestorFreezeInEffect(t *testing.T) {
	group := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, group, "leaf")
	require.NoError(t, group.Freeze())
	require.NoError(t, leaf.Freeze())

	require.NoError(t, leaf.Thaw())

	require.False(t, test.Value(t, leaf.FreezeRequested))
	require.True(t, test.Value(t, leaf.Events).Frozen)
}

func TestKillReachesDescendantsAndLeavesSiblingRunning(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	group := test.CgroupChild(t, parent, "workload")
	leaf := test.CgroupChild(t, group, "leaf")
	sibling := test.CgroupChild(t, parent, "sibling")
	started := time.Now()
	worker, _ := test.Child(t)
	require.NoError(t, group.AddProcess(worker.Pid))
	nested, _ := test.Child(t)
	require.NoError(t, leaf.AddProcess(nested.Pid))
	unrelated, input := test.Child(t)
	require.NoError(t, sibling.AddProcess(unrelated.Pid))
	watcher := test.CgroupWatcher(t, group)
	event := test.Value(t, group.Events)
	require.True(t, event.Populated)

	require.NoError(t, group.Kill())

	event = test.Value(t, group.Events)
	for event.Populated {
		event = test.Value(t, watcher.Read)
	}
	state, err := worker.Wait()
	require.NoError(t, err)
	require.Equal(t, test.KillSignal, test.ExitSignal(t, state))
	state, err = nested.Wait()
	require.NoError(t, err)
	require.Equal(t, test.KillSignal, test.ExitSignal(t, state))

	_, err = input.Write([]byte{0})
	require.NoError(t, err)
	state, err = unrelated.Wait()
	require.NoError(t, err)
	require.True(t, state.Success())
	require.Less(t, time.Since(started), 10*time.Second, "observe termination before any child reaches its cleanup timeout")
}

func TestKillRejectsThreadedGroup(t *testing.T) {
	threaded := test.ThreadedCgroup(t)

	require.ErrorIs(t, threaded.Kill(), test.ErrNotSupported)
}

func TestKillRejectsThreadedGroupThroughDelegationAlias(t *testing.T) {
	delegation, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, delegation.SetControllers([]cgroup.Controller{cgroup.CPU, cgroup.Memory, cgroup.PIDs}, nil))
	test.CgroupChild(t, delegation, "leaf")
	alias := filepath.Join(t.TempDir(), "delegation-link")
	require.NoError(t, os.Symlink(path+"/leaf", alias))
	t.Setenv("GO_LINUX_TEST_CGROUP", alias+"/..")

	threaded := test.ThreadedCgroup(t)

	require.ErrorIs(t, threaded.Kill(), test.ErrNotSupported)
}
