//go:build linux

package process_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/process"
	"github.com/stretchr/testify/require"
)

func TestChildSubreaperStateIsSharedByThreads(t *testing.T) {
	if !test.ProcessSupervisor(t) {
		return
	}

	thread := test.LockThread()
	require.NoError(t, process.EnableChildSubreaper())
	other := test.LockedThread(t, func() {
		require.True(t, test.Value(t, process.IsChildSubreaper))
		require.NoError(t, process.DisableChildSubreaper())
	})

	require.NotEqual(t, thread, other)
	require.False(t, test.Value(t, process.IsChildSubreaper))
}

func TestEnablingChildSubreaperLeavesTheParentUnchanged(t *testing.T) {
	before := test.Value(t, process.IsChildSubreaper)
	if !test.ProcessSupervisor(t) {
		require.Equal(t, before, test.Value(t, process.IsChildSubreaper))
		return
	}

	require.NoError(t, process.EnableChildSubreaper())
	require.True(t, test.Value(t, process.IsChildSubreaper))
}

func TestNewProcessDoesNotInheritChildSubreaperState(t *testing.T) {
	const child = "check-child-subreaper-inheritance"
	if os.Args[len(os.Args)-1] == child {
		require.False(t, test.Value(t, process.IsChildSubreaper))
		return
	}
	if !test.ProcessSupervisor(t) {
		return
	}

	require.NoError(t, process.EnableChildSubreaper())
	ctx, command := test.Command(t, t.Name(), "--", child)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", output)
}

func TestChildSubreaperStateSurvivesExec(t *testing.T) {
	const replaced = "check-child-subreaper-after-exec"
	if os.Args[len(os.Args)-1] == replaced {
		require.True(t, test.Value(t, process.IsChildSubreaper))
		return
	}
	if !test.ProcessSupervisor(t) {
		return
	}

	require.NoError(t, process.EnableChildSubreaper())
	test.Reexec(t, replaced)
}
