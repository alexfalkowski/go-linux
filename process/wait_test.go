//go:build linux

package process_test

import (
	"errors"
	"os"
	"os/signal"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/process"
	"github.com/stretchr/testify/require"
)

func TestSubreaperReapsAnAdoptedZombie(t *testing.T) {
	if !test.ProcessSupervisor(t) {
		return
	}

	require.NoError(t, process.EnableChildSubreaper())
	pid, input := test.Orphan(t)
	worker := test.Process(t, pid)
	_, err := input.Write([]byte{37})
	require.NoError(t, err)
	require.NoError(t, worker.WaitReady())
	test.ChildExitPending(t, pid)

	exit, ready, err := process.TryWait()
	require.NoError(t, err)
	require.True(t, ready)
	require.Equal(t, process.Exit{PID: pid, Code: 37}, exit)

	_, err = worker.Wait()
	require.ErrorIs(t, err, test.ErrNoChild, "wait-any must consume the zombie")
}

func TestTryWaitDistinguishesALiveChildFromNoChildren(t *testing.T) {
	if !test.ProcessSupervisor(t) {
		return
	}

	exit, ready, err := process.TryWait()
	require.ErrorIs(t, err, test.ErrNoChild)
	require.False(t, ready)
	require.Zero(t, exit)

	child, _ := test.Child(t)

	exit, ready, err = process.TryWait()
	require.NoError(t, err)
	require.False(t, ready)
	require.Zero(t, exit)
	require.NoError(t, child.Kill())
	_, err = child.Wait()
	require.NoError(t, err)
}

func TestTryWaitRejectsATraceStop(t *testing.T) {
	if !test.ProcessSupervisor(t) {
		return
	}

	child, input := test.Child(t)
	test.TraceChild(t, child)

	exit, ready, err := process.TryWait()
	require.ErrorIs(t, err, errors.ErrUnsupported)
	require.False(t, ready, "a trace stop does not reap the child")
	require.Zero(t, exit)

	test.DetachTrace(t, child)
	_, err = input.Write([]byte{0})
	require.NoError(t, err)
	state, err := child.Wait()
	require.NoError(t, err)
	require.True(t, state.Success(), "child must exit normally after detaching")
}

func TestWaitBlocksUntilAChildExits(t *testing.T) {
	if !test.ProcessSupervisor(t) {
		return
	}

	child, input := test.Child(t)
	waited := test.StartRead(t, process.Wait)
	_, err := input.Write([]byte{23})
	require.NoError(t, err)

	result := test.Receive(t, waited)
	require.NoError(t, result.Err)
	require.Equal(t, process.Exit{PID: child.Pid, Code: 23}, result.Value)
	require.NoError(t, child.Release())

	exit, err := process.Wait()
	require.ErrorIs(t, err, test.ErrNoChild)
	require.Zero(t, exit)
}

func TestPIDNamespaceInitForwardsSIGTERMAndReapsAnOrphan(t *testing.T) {
	if !test.PIDNamespaceInit(t) {
		return
	}

	require.Equal(t, 1, os.Getpid())
	require.False(t, test.Value(t, process.IsChildSubreaper))
	pid, _ := test.Orphan(t)
	worker := test.Process(t, pid)

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, test.TerminateSignal)
	defer signal.Stop(signals)
	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	require.Equal(t, test.TerminateSignal, test.Receive(t, signals))
	require.NoError(t, worker.Signal(test.TerminateSignal))

	exit, err := process.Wait()
	require.NoError(t, err)
	require.Equal(t, process.Exit{PID: pid, Code: -1, Signal: test.TerminateSignal}, exit)
}

func TestOrphanFixture(t *testing.T) {
	test.OrphanFixture(t)
}

func TestProcessChild(t *testing.T) {
	test.ProcessChild(t)
}
