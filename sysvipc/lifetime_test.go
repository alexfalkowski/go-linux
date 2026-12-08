//go:build linux

package sysvipc_test

import (
	"io/fs"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/capability"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/sysvipc"
	"github.com/stretchr/testify/require"
)

func TestQueueKeyLookupAndExplicitRemoval(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	const key sysvipc.Key = 913
	original := newQueue(t, key)
	duplicate, err := sysvipc.NewQueue(key, 0o600)
	require.ErrorIs(t, err, test.ErrExists)
	require.Nil(t, duplicate)
	require.Equal(t, []int32{int32(original.ID())}, test.SystemVQueueIDs(t))

	opened, err := sysvipc.OpenQueue(key)
	require.NoError(t, err)
	require.Equal(t, original.ID(), opened.ID())
	require.NoError(t, original.Send([]byte("queued"), 1, sysvipc.Nonblocking))
	stat, err := opened.Stat()
	require.NoError(t, err)
	require.Equal(t, key, stat.Key)
	require.Equal(t, uint64(6), stat.Bytes)
	require.NoError(t, opened.Remove())
	require.Empty(t, test.SystemVQueueIDs(t))

	missing, err := sysvipc.OpenQueue(key)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, missing)
	_, err = original.Stat()
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.ErrorIs(t, original.Remove(), test.ErrInvalidArgument)

	replacement := newQueue(t, key)
	require.NotEqual(t, original.ID(), replacement.ID())
	_, _, err = replacement.Receive(nil, sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking})
	require.ErrorIs(t, err, test.ErrNoMessage)
	private := newQueue(t, sysvipc.Private)
	another := newQueue(t, sysvipc.Private)
	require.NotEqual(t, private.ID(), another.ID())
	require.NoError(t, private.Remove())
	require.NoError(t, another.Remove())
	require.NoError(t, replacement.Remove())
	require.Empty(t, test.SystemVQueueIDs(t))
}

func TestQueueSurvivesCreatorExit(t *testing.T) {
	const key sysvipc.Key = 914
	args := os.Args
	if len(args) >= 2 && args[len(args)-2] == "system-v-creator" {
		test.RecordChildCoverage(t)
		require.Equal(t, args[len(args)-1], test.IPCNamespaceID(t))
		queue, err := sysvipc.NewQueue(key, 0o600)
		require.NoError(t, err)
		require.NoError(t, queue.Send([]byte("from creator"), 5, sysvipc.Nonblocking))
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	ctx, command := test.Command(t, t.Name(), "-test.v", "--", "system-v-creator", test.IPCNamespaceID(t))
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "creator exceeded its time bound")
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: "+t.Name()+" (")

	queue, err := sysvipc.OpenQueue(key)
	require.NoError(t, err)
	require.Equal(t, []int32{int32(queue.ID())}, test.SystemVQueueIDs(t))
	requireMessage(t, queue, sysvipc.MessageSelector{}, "from creator", 5)
	require.NoError(t, queue.Remove())
	require.Empty(t, test.SystemVQueueIDs(t))
}

func TestQueueOwnershipAndRejectedSettings(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	test.IPCUmask(t, 0o777)
	queue := newQueue(t, sysvipc.Private)
	stat, err := queue.Stat()
	require.NoError(t, err)
	require.Equal(t, sysvipc.Private, stat.Key)
	require.Equal(t, fs.FileMode(0o600), stat.Settings.Permissions, "System V creation ignores the umask")
	require.EqualValues(t, os.Geteuid(), stat.CreatorUID)
	require.EqualValues(t, os.Getegid(), stat.CreatorGID)
	require.Equal(t, stat.CreatorUID, stat.Settings.OwnerUID)
	require.Equal(t, stat.CreatorGID, stat.Settings.OwnerGID)
	require.Positive(t, stat.Settings.MaxBytes)
	require.False(t, stat.LastChange.IsZero())

	invalid := stat.Settings
	invalid.Permissions |= fs.ModeSetuid
	require.ErrorIs(t, queue.Set(invalid), os.ErrInvalid)

	oversized := stat.Settings
	oversized.MaxBytes = math.MaxInt32 + 1
	oversized.Permissions = 0o400
	require.ErrorIs(t, queue.Set(oversized), os.ErrInvalid)
	unchanged, err := queue.Stat()
	require.NoError(t, err)
	require.Equal(t, stat, unchanged)

	unauthorized := stat.Settings
	unauthorized.MaxBytes = math.MaxInt32
	unauthorized.Permissions = 0
	require.ErrorIs(t, queue.Set(unauthorized), test.ErrOperationNotPermitted)
	unchanged, err = queue.Stat()
	require.NoError(t, err)
	require.Equal(t, stat, unchanged)
}

func TestReplacesQueueSettingsAndEnforcesPermissions(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	queue := newQueue(t, sysvipc.Private)
	stat, err := queue.Stat()
	require.NoError(t, err)
	settings := stat.Settings
	settings.MaxBytes = 2
	settings.Permissions = 0o400
	require.NoError(t, queue.Set(settings))
	updated, err := queue.Stat()
	require.NoError(t, err)
	require.Equal(t, settings, updated.Settings)
	require.Equal(t, stat.CreatorUID, updated.CreatorUID)
	require.Equal(t, stat.CreatorGID, updated.CreatorGID)
	require.GreaterOrEqual(t, updated.LastChange.Unix(), stat.LastChange.Unix())
	require.ErrorIs(t, queue.Send(nil, 1, sysvipc.Nonblocking), test.ErrPermissionDenied)

	settings.Permissions = 0o200
	require.NoError(t, queue.Set(settings))
	_, err = queue.Stat()
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.NoError(t, queue.Send([]byte("ok"), 1, sysvipc.Nonblocking))
	_, _, err = queue.Receive(nil, sysvipc.ReceiveOptions{Wait: sysvipc.Nonblocking})
	require.ErrorIs(t, err, test.ErrPermissionDenied)

	settings.Permissions = 0o600
	settings.MaxBytes = 0
	require.NoError(t, queue.Set(settings))
	updated, err = queue.Stat()
	require.NoError(t, err)
	require.Equal(t, settings, updated.Settings)
	require.Equal(t, uint64(2), updated.Bytes, "lowering capacity preserves queued data")
	requireMessage(t, queue, sysvipc.MessageSelector{}, "ok", 1)
	require.ErrorIs(t, queue.Send(nil, 1, sysvipc.Nonblocking), test.ErrTryAgain)
}

func TestRemovalWakesBlockedReceiveAndSend(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	empty := newQueue(t, sysvipc.Private)
	receiver, received := startReceive(t, empty, test.LockThread)
	test.WaitForSystemVReceive(t, receiver, int(empty.ID()))

	full := newQueue(t, sysvipc.Private)
	stat, err := full.Stat()
	require.NoError(t, err)
	settings := stat.Settings
	settings.MaxBytes = 1
	require.NoError(t, full.Set(settings))
	require.NoError(t, full.Send([]byte("x"), 1, sysvipc.Nonblocking))

	started := make(chan int, 1)
	sent := make(chan error, 1)
	go func() {
		started <- test.LockThread()
		sent <- full.Send(nil, 2, sysvipc.Blocking)
	}()
	test.WaitForSystemVSend(t, test.Receive(t, started), int(full.ID()))

	require.NoError(t, empty.Remove())
	require.ErrorIs(t, test.Receive(t, received), test.ErrIdentifierRemoved)
	require.NoError(t, full.Remove())
	require.ErrorIs(t, test.Receive(t, sent), test.ErrIdentifierRemoved)
	require.Empty(t, test.SystemVQueueIDs(t))
}

func TestSignalInterruptsBlockedReceive(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	queue := newQueue(t, sysvipc.Private)
	interrupts := test.NotifyIPCInterrupt(t)
	lockReceiver := func() int {
		thread := test.LockThread()
		test.UnblockIPCInterrupt(t)
		return thread
	}
	thread, result := startReceive(t, queue, lockReceiver)
	test.WaitForSystemVReceive(t, thread, int(queue.ID()))
	test.InterruptIPCThread(t, thread)
	require.ErrorIs(t, test.Receive(t, result), test.ErrInterrupted)
	require.NotNil(t, test.Receive(t, interrupts))

	require.NoError(t, queue.Send([]byte("later"), 7, sysvipc.Nonblocking))
	requireMessage(t, queue, sysvipc.MessageSelector{}, "later", 7)
}

func startReceive(t *testing.T, queue *sysvipc.Queue, lockThread func() int) (int, <-chan error) {
	t.Helper()
	started := make(chan int, 1)
	result := make(chan error, 1)
	go func() {
		started <- lockThread()
		_, _, err := queue.Receive(nil, sysvipc.ReceiveOptions{})
		result <- err
	}()
	return test.Receive(t, started), result
}
