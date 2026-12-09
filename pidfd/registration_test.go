//go:build linux

package pidfd_test

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/epoll"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/pidfd"
	"github.com/alexfalkowski/go-linux/v7/timerfd"
	"github.com/stretchr/testify/require"
)

func TestRegisterObservesWorkerExitsAlongsideATimer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	first := exec.CommandContext(ctx, "/bin/cat")
	firstInput := test.StartWithInput(t, first)
	second := exec.CommandContext(ctx, "/bin/cat")
	secondInput := test.StartWithInput(t, second)

	firstProcess, err := pidfd.OpenProcess(first.Process)
	require.NoError(t, err)
	test.Cleanup(t, firstProcess)
	secondProcess, err := pidfd.OpenProcess(second.Process)
	require.NoError(t, err)
	test.Cleanup(t, secondProcess)

	poller := test.Poller(t)
	timer := test.Timer(t, timerfd.Monotonic)
	const interests = epoll.Readable | epoll.OneShot
	firstExit, err := firstProcess.Register(poller, interests)
	require.NoError(t, err)
	test.Cleanup(t, firstExit)
	secondExit, err := secondProcess.Register(poller, interests)
	require.NoError(t, err)
	test.Cleanup(t, secondExit)
	timerReady, err := timer.Register(poller, interests)
	require.NoError(t, err)
	test.Cleanup(t, timerReady)

	require.NoError(t, firstProcess.Close())
	_, err = timer.SetAfter(time.Millisecond, 0)
	require.NoError(t, err)
	requireReadyRegistration(t, poller, timerReady, epoll.Readable)

	require.NoError(t, firstInput.Close())
	requireReadyRegistration(t, poller, firstExit, epoll.Readable)
	require.NoError(t, first.Wait())

	var events [3]epoll.Event
	n, err := poller.Wait(events[:], 0)
	require.NoError(t, err)
	require.Zero(t, n, "the first registration was one-shot and the second worker is still live")

	require.NoError(t, secondInput.Close())
	requireReadyRegistration(t, poller, secondExit, epoll.Readable)
	require.NoError(t, secondExit.Close())
	require.NoError(t, secondProcess.WaitReady(), "closing a registration must leave the process handle usable")
	require.NoError(t, second.Wait())
}

func TestRegisterObservesAnAlreadyReapedWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/cat")
	input := test.StartWithInput(t, command)
	process := test.Process(t, command.Process.Pid)
	poller := test.Poller(t)
	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())

	reaped, err := process.Register(poller, epoll.Readable|epoll.OneShot)
	require.NoError(t, err)
	test.Cleanup(t, reaped)
	requireReadyRegistration(t, poller, reaped, epoll.Readable|epoll.Hangup)

	require.NoError(t, poller.Close())
	require.ErrorIs(t, reaped.Close(), os.ErrClosed)
	require.NoError(t, process.WaitReady(), "closing the poller must leave the process handle usable")
}

func TestRegisterRejectsInvalidInputsAndClosedOwners(t *testing.T) {
	poller := test.Poller(t)
	closedPoller := test.Poller(t)
	require.NoError(t, closedPoller.Close())
	process := test.Process(t, os.Getpid())
	before := test.Descriptors(t)

	registration, err := process.Register(nil, epoll.Readable)
	test.NoResource(t, registration, err, os.ErrInvalid)
	registration, err = new(pidfd.Process).Register(poller, epoll.Readable)
	test.NoResource(t, registration, err, os.ErrInvalid)
	registration, err = process.Register(poller, 1<<26)
	test.NoResource(t, registration, err, os.ErrInvalid)
	registration, err = process.Register(closedPoller, epoll.Readable)
	test.NoResource(t, registration, err, os.ErrClosed)
	require.Equal(t, before, test.Descriptors(t), "a rejected registration must not retain a duplicate")
	require.NoError(t, process.Signal(0))

	require.NoError(t, process.Close())
	registration, err = process.Register(poller, epoll.Readable)
	test.NoResource(t, registration, err, os.ErrClosed)
}

func TestRegisterCanRaceWithProcessCloseWithoutLeaking(t *testing.T) {
	poller := test.Poller(t)
	before := test.Descriptors(t)
	for range 25 {
		process := test.Process(t, os.Getpid())
		closed := make(chan error, 1)
		go func() {
			closed <- process.Close()
		}()

		registration, err := process.Register(poller, epoll.Readable)
		if err != nil {
			test.NoResource(t, registration, err, os.ErrClosed)
		} else {
			test.Cleanup(t, registration)
			require.NoError(t, registration.Close())
		}
		require.NoError(t, test.Receive(t, closed))
	}

	require.Equal(t, before, test.Descriptors(t), "close and registration must release all acquired descriptors")
}

func requireReadyRegistration(t *testing.T, poller *epoll.Poller, registration *epoll.Registration, ready epoll.Events) {
	t.Helper()

	var events [3]epoll.Event
	n, err := poller.Wait(events[:], time.Second)
	require.NoError(t, err)
	require.Equal(t, 1, n, "only the expected source should be ready")
	require.Same(t, registration, events[0].Registration)
	require.Equal(t, ready, events[0].Events)
}
