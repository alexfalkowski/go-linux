//go:build linux

package sysvipc_test

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/alexfalkowski/go-linux/v7/process"
	"github.com/alexfalkowski/go-linux/v7/sysvipc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitialSemaphoreValuesAndFailureCleanup(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	const key sysvipc.Key = 914
	set, err := sysvipc.NewSemaphoreSetWithValues(key, nil, 0o600)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, set)

	set, err = sysvipc.NewSemaphoreSetWithValues(key, []uint16{2, math.MaxInt16 + 1}, 0o600)
	require.ErrorIs(t, err, test.ErrRange)
	require.Nil(t, set)
	require.Empty(t, test.SystemVSemaphoreIDs(t), "a failed second write must remove the set")

	set, err = sysvipc.NewSemaphoreSetWithValues(key, []uint16{2, 0, math.MaxInt16}, 0o600)
	require.NoError(t, err)
	opened, err := sysvipc.OpenSemaphoreSet(key)
	require.NoError(t, err)
	require.Equal(t, set.ID(), opened.ID())
	requireSemaphoreValue(t, opened, 0, 2)
	requireSemaphoreValue(t, opened, 1, 0)
	requireSemaphoreValue(t, opened, 2, math.MaxInt16)

	duplicate, err := sysvipc.NewSemaphoreSetWithValues(key, []uint16{4}, 0o600)
	require.ErrorIs(t, err, test.ErrExists)
	require.Nil(t, duplicate)
	requireSemaphoreValue(t, opened, 0, 2)
	require.NoError(t, set.Remove())

	initializeWithoutRemoval := func() {
		test.RefuseSystemVSemaphoreRemoval(t)
		set, err = sysvipc.NewSemaphoreSetWithValues(sysvipc.Private, []uint16{2, math.MaxInt16 + 1}, 0o600)
	}
	test.LockedThread(t, initializeWithoutRemoval)
	require.Nil(t, set)
	require.ErrorIs(t, err, test.ErrRange)
	require.ErrorIs(t, err, test.ErrOperationNotPermitted)

	ids := test.SystemVSemaphoreIDs(t)
	require.Len(t, ids, 1)
	idPattern := fmt.Sprintf(`\b%d\b`, ids[0])
	require.Regexp(t, idPattern, err.Error(), "the error must identify the surviving semaphore set")

	survivor, err := sysvipc.SemaphoreSetFromID(sysvipc.SemaphoreSetID(ids[0]))
	require.NoError(t, err)
	requireSemaphoreValue(t, survivor, 0, 2)
	require.NoError(t, survivor.Remove())
	require.Empty(t, test.SystemVSemaphoreIDs(t))
}

func TestSemaphoreSetIdentityAndMetadata(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.IPCUmask(t, 0o777)
	const key sysvipc.Key = -914
	set := newSemaphoreSet(t, key, 2)
	duplicate, err := sysvipc.NewSemaphoreSet(key, 2, 0o600)
	require.ErrorIs(t, err, test.ErrExists)
	require.Nil(t, duplicate)
	require.Equal(t, []int32{int32(set.ID())}, test.SystemVSemaphoreIDs(t))

	opened, err := sysvipc.OpenSemaphoreSet(key)
	require.NoError(t, err)
	require.Equal(t, set.ID(), opened.ID())
	stat, err := opened.Stat()
	require.NoError(t, err)
	require.Equal(t, key, stat.Key)
	require.EqualValues(t, 2, stat.Count)
	require.Equal(t, fs.FileMode(0o600), stat.Settings.Permissions, "creation ignores umask")
	require.EqualValues(t, os.Geteuid(), stat.CreatorUID)
	require.EqualValues(t, os.Getegid(), stat.CreatorGID)
	require.Equal(t, stat.CreatorUID, stat.Settings.OwnerUID)
	require.Equal(t, stat.CreatorGID, stat.Settings.OwnerGID)
	require.True(t, stat.LastOperation.IsZero())
	require.WithinDuration(t, time.Now(), stat.LastChange, 5*time.Second)

	requireSemaphoreValue(t, opened, 1, 0)
	pid, err := opened.LastPID(1)
	require.NoError(t, err)
	require.Zero(t, pid)
	require.NoError(t, opened.SetValue(1, 5))
	requireSemaphoreValue(t, set, 1, 5)
	pid, err = opened.LastPID(1)
	require.NoError(t, err)
	require.Equal(t, os.Getpid(), pid)

	require.NoError(t, opened.Remove())
	require.Empty(t, test.SystemVSemaphoreIDs(t))
	missing, err := sysvipc.OpenSemaphoreSet(key)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, missing)
	_, err = set.Stat()
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.ErrorIs(t, set.Remove(), test.ErrInvalidArgument)
}

func TestSemaphoreSettingsEnforceReadAndAlterPermissions(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	set := newSemaphoreSet(t, sysvipc.Private, 1)
	stat, err := set.Stat()
	require.NoError(t, err)
	settings := stat.Settings
	settings.Permissions = fs.ModeSetuid
	require.ErrorIs(t, set.Set(settings), os.ErrInvalid)
	unchanged, err := set.Stat()
	require.NoError(t, err)
	require.Equal(t, stat, unchanged)

	settings.Permissions = 0o400
	require.NoError(t, set.Set(settings))
	require.NoError(t, set.Operate([]sysvipc.SemaphoreOperation{{}}))
	adjust := []sysvipc.SemaphoreOperation{{Adjustment: 1}}
	require.ErrorIs(t, set.Operate(adjust), test.ErrPermissionDenied)
	require.ErrorIs(t, set.SetValue(0, 1), test.ErrPermissionDenied)
	requireSemaphoreValue(t, set, 0, 0)

	settings.Permissions = 0o200
	require.NoError(t, set.Set(settings))
	_, err = set.Stat()
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	_, err = set.Value(0)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.NoError(t, set.Operate(adjust))

	settings.Permissions = 0o600
	require.NoError(t, set.Set(settings))
	updated, err := set.Stat()
	require.NoError(t, err)
	require.Equal(t, settings, updated.Settings)
	require.Equal(t, stat.CreatorUID, updated.CreatorUID)
	require.Equal(t, stat.CreatorGID, updated.CreatorGID)
	require.WithinDuration(t, time.Now(), updated.LastOperation, 5*time.Second)
	requireSemaphoreValue(t, set, 0, 1)
}

func TestSemaphoreBatchWaitsAndCommitsAcrossProcesses(t *testing.T) {
	if peer := semaphorePeer(t, "batch"); peer != nil {
		operations := []sysvipc.SemaphoreOperation{
			{Index: 0, Adjustment: -1},
			{Index: 1, Adjustment: -2},
			{Index: 0},
			{Index: 2, Adjustment: 1},
		}
		require.NoError(t, peer.Operate(operations))
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 3)
	require.NoError(t, set.SetValue(0, 1))
	require.NoError(t, set.SetValue(1, 1))
	worker, input := test.StartIPCPeer(t, "batch", int32(set.ID()))
	require.NoError(t, input.Close())
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		waiting, err := set.WaitingForIncrease(1)
		require.NoError(collect, err)
		require.Equal(collect, 1, waiting)
	}, 5*time.Second, time.Millisecond)
	requireSemaphoreValue(t, set, 0, 1)
	requireSemaphoreValue(t, set, 1, 1)
	requireSemaphoreValue(t, set, 2, 0)

	require.NoError(t, set.SetValue(1, 2))
	require.NoError(t, worker.Wait())
	requireSemaphoreValue(t, set, 0, 0)
	requireSemaphoreValue(t, set, 1, 0)
	requireSemaphoreValue(t, set, 2, 1)
	pid, err := set.LastPID(2)
	require.NoError(t, err)
	require.Equal(t, worker.Process.Pid, pid)
}

func TestSemaphoreTimedAndNonblockingBatchFailuresKeepValues(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 2)
	require.NoError(t, set.SetValue(1, 1))
	operations := []sysvipc.SemaphoreOperation{
		{Index: 0, Adjustment: 1, Flags: sysvipc.SemaphoreUndo},
		{Index: 1, Flags: sysvipc.SemaphoreNowait},
	}
	require.ErrorIs(t, set.Operate(operations), test.ErrTryAgain)
	requireSemaphoreValue(t, set, 0, 0)
	requireSemaphoreValue(t, set, 1, 1)

	operations[1].Flags = 0
	require.ErrorIs(t, set.OperateTimed(operations, 0), test.ErrTryAgain)
	const timeout = 50 * time.Millisecond
	start := time.Now()
	require.ErrorIs(t, set.OperateTimed(operations, timeout), test.ErrTryAgain)
	require.GreaterOrEqual(t, time.Since(start), timeout)
	requireSemaphoreValue(t, set, 0, 0)
	requireSemaphoreValue(t, set, 1, 1)

	require.NoError(t, set.SetValue(1, 0))
	require.NoError(t, set.OperateTimed(operations, 0))
	requireSemaphoreValue(t, set, 0, 1)
}

func TestSemaphoreUndoAppliesOnWorkerExit(t *testing.T) {
	if peer := semaphorePeer(t, "undo"); peer != nil {
		rejected := []sysvipc.SemaphoreOperation{
			{Index: 2, Adjustment: -1, Flags: sysvipc.SemaphoreUndo},
			{Index: 1, Flags: sysvipc.SemaphoreNowait},
		}
		require.ErrorIs(t, peer.Operate(rejected), test.ErrTryAgain)

		operations := []sysvipc.SemaphoreOperation{
			{Index: 0, Adjustment: -1, Flags: sysvipc.SemaphoreUndo | sysvipc.SemaphoreNowait},
			{Index: 1, Adjustment: -1, Flags: sysvipc.SemaphoreUndo},
			{Index: 2, Adjustment: -1},
			{Index: 3, Adjustment: 1},
		}
		require.NoError(t, peer.Operate(operations))
		_, err := io.Copy(io.Discard, os.Stdin)
		require.NoError(t, err)
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 4)
	require.NoError(t, set.SetValue(0, 1))
	require.NoError(t, set.SetValue(1, 1))
	require.NoError(t, set.SetValue(2, 1))
	worker, input := test.StartIPCPeer(t, "undo", int32(set.ID()))
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		ready, err := set.Value(3)
		require.NoError(collect, err)
		require.EqualValues(collect, 1, ready)
	}, 5*time.Second, time.Millisecond)
	requireSemaphoreValue(t, set, 0, 0)
	requireSemaphoreValue(t, set, 1, 0)
	requireSemaphoreValue(t, set, 2, 0)

	require.NoError(t, set.SetValue(1, 2))
	require.NoError(t, input.Close())
	require.NoError(t, worker.Wait())
	requireSemaphoreValue(t, set, 0, 1)
	requireSemaphoreValue(t, set, 1, 2)
	requireSemaphoreValue(t, set, 2, 0)
}

func TestSemaphoreRemovalWakesBlockedZeroWait(t *testing.T) {
	if peer := semaphorePeer(t, "removal"); peer != nil {
		require.ErrorIs(t, peer.Operate([]sysvipc.SemaphoreOperation{{}}), test.ErrIdentifierRemoved)
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 1)
	require.NoError(t, set.SetValue(0, 1))
	worker, input := test.StartIPCPeer(t, "removal", int32(set.ID()))
	require.NoError(t, input.Close())
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		waiting, err := set.WaitingForZero(0)
		require.NoError(collect, err)
		require.Equal(collect, 1, waiting)
	}, 5*time.Second, time.Millisecond)
	waiting, err := set.WaitingForIncrease(0)
	require.NoError(t, err)
	require.Zero(t, waiting)

	require.NoError(t, set.Remove())
	require.NoError(t, worker.Wait())
	require.Empty(t, test.SystemVSemaphoreIDs(t))
}

func TestSemaphorePeerDiesWithItsParent(t *testing.T) {
	if peer := semaphorePeer(t, "blocked"); peer != nil {
		err := peer.Operate([]sysvipc.SemaphoreOperation{{Adjustment: -1}})
		require.ErrorIs(t, err, test.ErrIdentifierRemoved, "fixture cleanup removed the set")
		return
	}
	if set := semaphorePeer(t, "launcher"); set != nil {
		worker, input := test.StartIPCPeer(t, "blocked", int32(set.ID()))
		require.NoError(t, input.Close())
		require.NoError(t, worker.Wait())
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	require.NoError(t, process.EnableChildSubreaper())
	set := newSemaphoreSet(t, sysvipc.Private, 1)
	launcher, input := test.StartIPCPeer(t, "launcher", int32(set.ID()))
	require.NoError(t, input.Close())
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		waiting, err := set.WaitingForIncrease(0)
		require.NoError(collect, err)
		require.Equal(collect, 1, waiting)
	}, 5*time.Second, time.Millisecond)

	require.NoError(t, launcher.Process.Kill())
	require.Error(t, launcher.Wait())
	exit, err := process.Wait()
	require.NoError(t, err)
	require.Equal(t, test.KillSignal, exit.Signal, "the blocked peer dies with its launcher")
}

func TestIPCNamespaceEntryAppliesDetachedThreadUndo(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 1)
	require.NoError(t, set.SetValue(0, 1))
	ipc := test.Namespace(t, namespace.IPC)
	test.LockedThread(t, func() {
		require.NoError(t, ipc.Enter())
		reserve := []sysvipc.SemaphoreOperation{{Adjustment: -1, Flags: sysvipc.SemaphoreUndo}}
		require.NoError(t, set.Operate(reserve))
		requireSemaphoreValue(t, set, 0, 0)

		// Reenter the same namespace to drop this thread's undo list while the set stays accessible.
		require.NoError(t, ipc.Enter())
		requireSemaphoreValue(t, set, 0, 1)
	})
}

func TestSemaphoreTimedWaitReturnsSignalInterruption(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 1)
	interrupts := test.NotifyIPCInterrupt(t)
	started := make(chan int, 1)
	result := make(chan error, 1)
	go func() {
		thread := test.LockThread()
		test.UnblockIPCInterrupt(t)
		started <- thread
		result <- set.OperateTimed([]sysvipc.SemaphoreOperation{{Adjustment: -1}}, 10*time.Second)
	}()
	thread := test.Receive(t, started)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		waiting, err := set.WaitingForIncrease(0)
		require.NoError(collect, err)
		require.Equal(collect, 1, waiting)
	}, 5*time.Second, time.Millisecond)

	test.InterruptIPCThread(t, thread)
	require.ErrorIs(t, test.Receive(t, result), test.ErrInterrupted)
	require.NotNil(t, test.Receive(t, interrupts))
	requireSemaphoreValue(t, set, 0, 0)
}

func TestRejectsInvalidSemaphoreInputsWithoutCreatingSets(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	invalid, err := sysvipc.NewSemaphoreSet(sysvipc.Private, 0, 0o600)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	invalid, err = sysvipc.NewSemaphoreSet(sysvipc.Private, math.MaxInt32+1, 0o600)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	invalid, err = sysvipc.NewSemaphoreSet(sysvipc.Private, 1, fs.ModeSticky)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	invalid, err = sysvipc.OpenSemaphoreSet(sysvipc.Private)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	invalid, err = sysvipc.SemaphoreSetFromID(-1)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, invalid)
	require.Empty(t, test.SystemVSemaphoreIDs(t))

	zero := new(sysvipc.SemaphoreSet)
	require.EqualValues(t, -1, zero.ID())
	require.ErrorIs(t, zero.Remove(), os.ErrInvalid)
	_, err = zero.Stat()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, zero.Operate([]sysvipc.SemaphoreOperation{{}}), os.ErrInvalid)
	address, err := sysvipc.SemaphoreSetFromID(0)
	require.NoError(t, err)
	require.Zero(t, address.ID(), "zero is a valid numeric Linux ID")
}

func TestSemaphoreBatchErrorsDoNotApplyEarlierAdjustments(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	set := newSemaphoreSet(t, sysvipc.Private, 2)
	require.NoError(t, set.SetValue(1, math.MaxInt16))
	operations := []sysvipc.SemaphoreOperation{{Adjustment: 1}, {Index: 1, Adjustment: 1}}
	require.ErrorIs(t, set.Operate(operations), test.ErrRange)
	require.ErrorIs(t, set.SetValue(1, math.MaxInt16+1), test.ErrRange)
	operations[1].Index = 2
	require.ErrorIs(t, set.Operate(operations), test.ErrFileTooLarge)
	_, err := set.Value(2)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	_, err = set.Value(math.MaxInt32 + 1)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = set.WaitingForIncrease(math.MaxUint16 + 1)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = set.WaitingForZero(math.MaxUint16 + 1)
	require.ErrorIs(t, err, os.ErrInvalid)

	operations[1].Index = math.MaxUint16 + 1
	require.ErrorIs(t, set.Operate(operations), os.ErrInvalid)
	operations[1].Index = 1
	operations[1].Flags = sysvipc.SemaphoreFlags(0x80)
	require.ErrorIs(t, set.Operate(operations), os.ErrInvalid)
	require.ErrorIs(t, set.Operate(nil), os.ErrInvalid)
	require.ErrorIs(t, set.Operate(test.OversizedSemaphoreBatch(t)), test.ErrArgumentListTooLong)
	require.ErrorIs(t, set.OperateTimed(operations[:1], -1), os.ErrInvalid)
	requireSemaphoreValue(t, set, 0, 0)
	requireSemaphoreValue(t, set, 1, math.MaxInt16)
}

func newSemaphoreSet(t *testing.T, key sysvipc.Key, count int) *sysvipc.SemaphoreSet {
	t.Helper()
	set, err := sysvipc.NewSemaphoreSet(key, count, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() {
		err := set.Remove()
		if !errors.Is(err, test.ErrInvalidArgument) {
			require.NoError(t, err)
		}
	})
	return set
}

func requireSemaphoreValue(t *testing.T, set *sysvipc.SemaphoreSet, index sysvipc.SemaphoreIndex, expected uint16) {
	t.Helper()
	value, err := set.Value(index)
	require.NoError(t, err)
	require.Equal(t, expected, value, "semaphore %d", index)
}

func semaphorePeer(t *testing.T, role string) *sysvipc.SemaphoreSet {
	t.Helper()
	id, peer := test.IPCPeerID(t, role)
	if !peer {
		return nil
	}

	set, err := sysvipc.SemaphoreSetFromID(sysvipc.SemaphoreSetID(id))
	require.NoError(t, err)
	return set
}
