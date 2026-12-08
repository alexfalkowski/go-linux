//go:build linux

package rlimit_test

import (
	"io"
	"math"
	"os"
	"sync"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/rlimit"
	"github.com/stretchr/testify/require"
)

func TestGetReadsNativeDescriptorLimits(t *testing.T) {
	soft, hard := test.NativeOpenFileLimits(t)

	limits, err := rlimit.Get(rlimit.OpenFiles)
	require.NoError(t, err)
	require.Equal(t, rlimit.Limits{Soft: soft, Hard: hard}, limits)
}

func TestSwapConstrainsOnlyTheChild(t *testing.T) {
	const marker = "descriptor-limit"
	if os.Args[len(os.Args)-1] == marker {
		checkDescriptorLimit(t)
		return
	}

	parent, err := rlimit.Get(rlimit.OpenFiles)
	require.NoError(t, err)

	ctx, command := test.Command(t, t.Name(), "--", marker)
	reader, writer := test.Pipe(t)
	command.Stdin = reader
	output := test.CaptureCommand(t, command)
	require.Equal(t, byte(1), test.ChildMarker(t, output))

	child := rlimit.ProcessID(command.Process.Pid)
	initial, err := child.Get(rlimit.OpenFiles)
	require.NoError(t, err)
	require.Positive(t, initial.Soft)

	restricted := rlimit.Limits{Hard: initial.Hard}
	previous, err := child.Swap(rlimit.OpenFiles, restricted)
	require.NoError(t, err)
	require.Equal(t, initial, previous)

	current, err := child.Get(rlimit.OpenFiles)
	require.NoError(t, err)
	require.Equal(t, restricted, current)

	_, err = writer.Write([]byte{1})
	require.NoError(t, err)
	require.Equal(t, byte(2), test.ChildMarker(t, output))

	// Restore descriptor allocation before the covered child writes its report.
	_, err = child.Swap(rlimit.OpenFiles, initial)
	require.NoError(t, err)
	_, err = writer.Write([]byte{2})
	require.NoError(t, err)

	log, err := io.ReadAll(output)
	require.NoError(t, err)
	require.NoError(t, command.Wait(), "%s", log)
	require.NoError(t, ctx.Err())

	current, err = rlimit.Get(rlimit.OpenFiles)
	require.NoError(t, err)
	require.Equal(t, parent, current)
}

func TestConcurrentSwapsReturnEachAtomicPredecessor(t *testing.T) {
	process, input := test.Child(t)
	child := rlimit.ProcessID(process.Pid)
	initial, err := child.Get(rlimit.OpenFiles)
	require.NoError(t, err)

	const updates uint64 = 12
	require.Greater(t, initial.Soft, updates, "distinct soft limits for the fixture")
	results := make(chan test.ReadResult[rlimit.Limits], updates)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for index := range updates {
		workers.Go(func() {
			<-start
			previous, err := child.Swap(rlimit.OpenFiles, rlimit.Limits{Soft: index + 1, Hard: initial.Hard})
			results <- test.ReadResult[rlimit.Limits]{Value: previous, Err: err}
		})
	}
	close(start)
	workers.Wait()

	want := make([]rlimit.Limits, 1, updates+1)
	want[0] = initial
	observed := make([]rlimit.Limits, 0, updates+1)
	for index := range updates {
		want = append(want, rlimit.Limits{Soft: index + 1, Hard: initial.Hard})
		result := <-results
		require.NoError(t, result.Err)
		observed = append(observed, result.Value)
	}
	final, err := child.Swap(rlimit.OpenFiles, initial)
	require.NoError(t, err)
	observed = append(observed, final)

	require.ElementsMatch(t, want, observed)
	_, err = input.Write([]byte{0})
	require.NoError(t, err)
	state, err := process.Wait()
	require.NoError(t, err)
	require.True(t, state.Success())
}

func TestSwapRejectsInvalidLimitRelationship(t *testing.T) {
	initial, err := rlimit.Get(rlimit.CoreSize)
	require.NoError(t, err)

	previous, err := rlimit.Swap(rlimit.CoreSize, rlimit.Limits{Soft: rlimit.Unlimited, Hard: rlimit.Unlimited - 1})
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.Empty(t, previous)

	current, err := rlimit.Get(rlimit.CoreSize)
	require.NoError(t, err)
	require.Equal(t, initial, current)
}

func TestUnknownResourcePreservesEINVAL(t *testing.T) {
	const resource rlimit.Resource = math.MaxUint32

	_, err := rlimit.Get(resource)
	require.ErrorIs(t, err, test.ErrInvalidArgument)

	_, err = rlimit.Swap(resource, rlimit.Limits{})
	require.ErrorIs(t, err, test.ErrInvalidArgument)
}

func TestExplicitProcessIDRejectsInvalidTargets(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		process rlimit.ProcessID
	}{
		{name: "zero"},
		{name: "negative", process: -1},
		{name: "outside native range", process: math.MaxInt32 + 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			_, err := scenario.process.Get(rlimit.CoreSize)
			require.ErrorIs(t, err, os.ErrInvalid)

			_, err = scenario.process.Swap(rlimit.CoreSize, rlimit.Limits{})
			require.ErrorIs(t, err, os.ErrInvalid)
		})
	}
}

func TestGetReapedProcessPreservesESRCH(t *testing.T) {
	process, input := test.Child(t)
	_, err := input.Write([]byte{0})
	require.NoError(t, err)
	state, err := process.Wait()
	require.NoError(t, err)
	require.True(t, state.Success())

	child := rlimit.ProcessID(process.Pid)
	_, err = child.Get(rlimit.CoreSize)
	require.ErrorIs(t, err, test.ErrNoProcess)
}

func TestSwapMissingProcessPreservesESRCH(t *testing.T) {
	// A valid pid_t above Linux's PID ceiling cannot be reassigned during the write.
	const missing rlimit.ProcessID = math.MaxInt32
	_, err := missing.Swap(rlimit.CoreSize, rlimit.Limits{})
	require.ErrorIs(t, err, test.ErrNoProcess)
}

func TestGetRejectsDifferentUID(t *testing.T) {
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "rootless" {
		t.Skip("different-UID permission denial requires profile=rootless")
	}

	uid := test.ProcessUID(t, 1)
	if os.Getuid() == 0 || int64(uid) == int64(os.Getuid()) {
		const reason = "different-UID permission denial needs an ordinary-user runner with a different-UID PID 1"
		require.False(t, options.Required(), reason)
		t.Skip(reason)
	}

	_, err = rlimit.ProcessID(1).Get(rlimit.OpenFiles)
	require.ErrorIs(t, err, test.ErrOperationNotPermitted)
}

func TestHardLimitCannotBeRaisedWithoutPrivilege(t *testing.T) {
	if !test.LimitProcess(t) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))

	_, err := rlimit.Swap(rlimit.CoreSize, rlimit.Limits{})
	require.NoError(t, err)

	_, err = rlimit.Swap(rlimit.CoreSize, rlimit.Limits{Hard: 1})
	require.ErrorIs(t, err, test.ErrOperationNotPermitted)

	current, err := rlimit.Get(rlimit.CoreSize)
	require.NoError(t, err)
	require.Empty(t, current)
}

func TestHardLimitAcceptsUnsignedValuesAndUnlimitedWithPrivilege(t *testing.T) {
	test.RequirePrivilegedResourceLimits(t)
	if !test.LimitProcess(t) {
		return
	}

	_, err := rlimit.Swap(rlimit.CoreSize, rlimit.Limits{})
	require.NoError(t, err)

	wide := rlimit.Limits{Soft: 1 << 63, Hard: rlimit.Unlimited}
	previous, err := rlimit.Swap(rlimit.CoreSize, wide)
	require.NoError(t, err)
	require.Empty(t, previous)

	observed, err := rlimit.Get(rlimit.CoreSize)
	require.NoError(t, err)
	require.Equal(t, wide, observed)
}

func TestProcessChild(t *testing.T) {
	test.ProcessChild(t)
}

func checkDescriptorLimit(t *testing.T) {
	t.Helper()

	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	require.Equal(t, byte(1), test.ChildMarker(t, os.Stdin))

	file, err := os.Open(os.DevNull)
	if file != nil {
		require.NoError(t, file.Close())
	}
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)

	_, err = os.Stdout.Write([]byte{2})
	require.NoError(t, err)
	require.Equal(t, byte(2), test.ChildMarker(t, os.Stdin))
}
