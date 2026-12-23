//go:build linux

package seccomp_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/stretchr/testify/require"
)

func TestListenRejectsAllThreadsBeforeChangingPolicy(t *testing.T) {
	if !test.SeccompProcess(t) {
		return
	}

	test.LockThread()
	filter := test.SeccompSyscallFilter(t, test.ProcessGroupSyscall, uint32(seccomp.Notify))
	before := test.NoNewPrivileges(t)
	count := test.SeccompFilterCount(t)

	listener, err := filter.Listen(seccomp.Options{Synchronization: seccomp.AllThreads, Privileges: seccomp.SetNoNewPrivileges})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, listener)
	require.Equal(t, before, test.NoNewPrivileges(t))
	require.Equal(t, count, test.SeccompFilterCount(t))
}

func TestLoadRejectsNotifyBeforeChangingPolicy(t *testing.T) {
	if !test.SeccompProcess(t) {
		return
	}

	test.LockThread()
	filter := test.SeccompSyscallFilter(t, test.ProcessGroupSyscall, uint32(seccomp.Notify))
	before := test.NoNewPrivileges(t)
	count := test.SeccompFilterCount(t)

	err := filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Equal(t, before, test.NoNewPrivileges(t))
	require.Equal(t, count, test.SeccompFilterCount(t))
}

func TestListenRequiresNotificationAction(t *testing.T) {
	filter := test.SeccompFilter(t, []seccomp.Instruction{{Code: seccomp.Return, K: uint32(seccomp.Allow)}})

	listener, err := filter.Listen(seccomp.Options{Synchronization: seccomp.CallingThread})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, listener)
}

func TestZeroListenerOwnsNoResource(t *testing.T) {
	var listener seccomp.Listener

	_, err := listener.Receive()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, listener.ValidateID(0), os.ErrInvalid)
	require.ErrorIs(t, listener.Respond(0, 0), os.ErrInvalid)
	require.ErrorIs(t, listener.RespondError(0, test.ErrPermissionDenied), os.ErrInvalid)
	require.ErrorIs(t, listener.Continue(0), os.ErrInvalid)
	require.ErrorIs(t, listener.Close(), os.ErrInvalid)
}

func TestListenerOwnsACloseOnExecDescriptor(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	test.LockThread()
	filter := test.SeccompSyscallFilter(t, test.ProcessGroupSyscall, uint32(seccomp.Notify))
	before := test.Descriptors(t)

	listener, err := filter.Listen(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges})
	require.NoError(t, err)
	test.Cleanup(t, listener)
	test.CloseOnExec(t, test.NewDescriptor(t, before))

	require.NoError(t, listener.Close())
	require.Equal(t, before, test.Descriptors(t))
}

func TestListenReturnsWithFcntlNotifications(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	test.LockThread()
	filter := test.SeccompSyscallFilter(t, test.FcntlSyscall, uint32(seccomp.Notify))
	options := seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}

	listener, err := filter.Listen(options)
	require.NoError(t, err)
	require.NoError(t, listener.Close())
}

func TestListenDoesNotRetainASecondListenerOnFailure(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	test.LockThread()
	filter := test.SeccompSyscallFilter(t, test.ProcessGroupSyscall, uint32(seccomp.Notify))
	options := seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}
	listener, err := filter.Listen(options)
	require.NoError(t, err)
	test.Cleanup(t, listener)
	before := test.Descriptors(t)
	count := test.SeccompFilterCount(t)

	second, err := filter.Listen(options)
	require.ErrorIs(t, err, test.ErrBusy)
	require.Nil(t, second)
	require.Equal(t, before, test.Descriptors(t))
	require.Equal(t, count, test.SeccompFilterCount(t))
}

func TestNotificationPreservesSyscallDataAndReturnsSyntheticValue(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	architecture, err := seccomp.NativeArchitecture()
	require.NoError(t, err)

	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	require.EqualValues(t, test.ProcessGroupSyscall, request.Syscall)
	require.Equal(t, architecture, request.Architecture)
	require.EqualValues(t, target.Command.Process.Pid, request.Arguments[0])
	require.NotZero(t, request.InstructionPointer)
	require.Zero(t, request.Flags)

	const value = int64(1<<48 | 23)
	require.NoError(t, listener.Respond(request.ID, value))

	result := target.Result(t)
	require.EqualValues(t, result.ThreadID, request.ThreadID)
	require.Zero(t, result.Errno)
	require.Equal(t, value, result.Value)
}

func TestNotificationReturnsSyntheticErrno(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	require.NoError(t, listener.RespondError(request.ID, test.ErrPermissionDenied))

	require.Equal(t, test.ErrPermissionDenied, target.Result(t).Errno)
}

func TestNotificationContinueExecutesTheOriginalSyscall(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	group, err := test.ProcessGroup(target.Command.Process.Pid)
	require.NoError(t, err)
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	require.NoError(t, listener.Continue(request.ID))

	result := target.Result(t)
	require.Zero(t, result.Errno)
	require.EqualValues(t, group, result.Value)
}

func TestNotificationRejectsInvalidResponsesWithoutAnswering(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	require.ErrorIs(t, listener.Respond(request.ID, -4095), os.ErrInvalid)
	require.ErrorIs(t, listener.Respond(request.ID, -1), os.ErrInvalid)
	require.ErrorIs(t, listener.RespondError(request.ID, 0), os.ErrInvalid)
	require.ErrorIs(t, listener.RespondError(request.ID, 4096), os.ErrInvalid)
	require.NoError(t, listener.Respond(request.ID, -4096))

	result := target.Result(t)
	require.Zero(t, result.Errno)
	require.EqualValues(t, -4096, result.Value)
}

func TestTargetExitInvalidatesNotificationID(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)
	require.NoError(t, listener.ValidateID(request.ID))

	require.NoError(t, target.Command.Process.Kill())
	var exit *exec.ExitError
	require.ErrorAs(t, target.Command.Wait(), &exit)

	require.ErrorIs(t, listener.ValidateID(request.ID), test.ErrNotExist)
	require.ErrorIs(t, listener.Respond(request.ID, 0), test.ErrNotExist)
	_, err = listener.Receive()
	require.ErrorIs(t, err, test.ErrNotExist)
}

func TestClosingListenerDischargesPendingAndFutureNotifications(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	t.Run("pending", func(t *testing.T) {
		listener, target := test.StartNotificationTarget(t)
		target.Call(t)
		request, err := listener.Receive()
		require.NoError(t, err)

		require.NoError(t, listener.Close())

		require.Equal(t, test.ErrNotImplemented, target.Result(t).Errno)
		require.ErrorIs(t, listener.ValidateID(request.ID), os.ErrClosed)
		require.ErrorIs(t, listener.Continue(request.ID), os.ErrClosed)
		_, err = listener.Receive()
		require.ErrorIs(t, err, os.ErrClosed)
		require.ErrorIs(t, listener.Close(), os.ErrClosed)
	})
	t.Run("future", func(t *testing.T) {
		listener, target := test.StartNotificationTarget(t)

		require.NoError(t, listener.Close())
		target.Call(t)

		require.Equal(t, test.ErrNotImplemented, target.Result(t).Errno)
	})
}

func TestCloseDoesNotInterruptAnInFlightReceive(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	received := test.StartNotificationReceive(t, listener)

	require.NoError(t, listener.Close())
	test.Pending(t, received)

	require.NoError(t, target.Command.Process.Kill())
	var exit *exec.ExitError
	require.ErrorAs(t, target.Command.Wait(), &exit)
	require.ErrorIs(t, test.Receive(t, received).Err, test.ErrNotExist)
}

func TestDeferredCloseReleasesTargetAfterReceive(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationTarget(t)
	received := test.StartNotificationReceive(t, listener)

	require.NoError(t, listener.Close())
	target.Call(t)
	notification := test.Receive(t, received)
	require.NoError(t, notification.Err)
	require.EqualValues(t, test.ProcessGroupSyscall, notification.Value.Syscall)

	result := target.Result(t)
	require.Equal(t, test.ErrNotImplemented, result.Errno)
}

func TestNotificationTarget(t *testing.T) {
	test.RunNotificationTarget(t)
}

func TestRestartRequiresListener(t *testing.T) {
	filter := test.SeccompSyscallFilter(t, test.ProcessGroupSyscall, uint32(seccomp.Allow))
	err := filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Flags: seccomp.RestartBeforeReceive})
	require.ErrorIs(t, err, os.ErrInvalid)
}
