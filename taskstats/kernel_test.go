//go:build linux

package taskstats_test

import (
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/alexfalkowski/go-linux/v7/taskstats"
	"github.com/stretchr/testify/require"
)

func TestEmptySubscriptionAndZeroListener(t *testing.T) {
	listener, err := taskstats.Open(sched.CPUSet{})
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, listener)

	var zero taskstats.Listener
	require.ErrorIs(t, zero.Subscribe(), os.ErrInvalid)
	records, err := zero.ReadRecords()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Empty(t, records)
	require.ErrorIs(t, zero.SetReadDeadline(time.Time{}), os.ErrInvalid)
	require.ErrorIs(t, zero.Close(), os.ErrInvalid)
}

func TestTaskstatsExitAccounting(t *testing.T) {
	test.RunTaskstatsWorker(t)

	cpu, cpus := taskstatsCPU(t)
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	listener := listenForTaskstats(t, cpus)
	worker := test.StartTaskstatsWorker(t, cpu)
	pid := uint32(worker.Process.Pid) //nolint:gosec // The started child has a positive Linux PID.
	require.NoError(t, listener.SetReadDeadline(time.Now().Add(30*time.Second)))

	for {
		records, err := listener.ReadRecords()
		require.NoError(t, err, "read the reaped worker's taskstats record for PID %d", pid)
		if len(records) == 2 && records[1].Kind == taskstats.ThreadGroup && records[1].ID == pid {
			require.NoError(t, worker.Wait())
			// Exec drained the worker's Go runtime threads. The last task,
			// the shell, exits with the same PID and the group's totals.
			require.Equal(t, taskstats.Task, records[0].Kind)
			require.Equal(t, pid, records[0].ID)
			require.Positive(t, records[0].UserCPU+records[0].SystemCPU, "exiting task CPU time")
			if options.Kernel == testenv.RequirePinnedKernel {
				require.Positive(t, records[1].UserCPU+records[1].SystemCPU, "thread-group CPU time")
			}
			break
		}
	}
}

func TestTaskstatsCloseInterruptsRead(t *testing.T) {
	_, cpus := taskstatsCPU(t)
	listener := listenForTaskstats(t, cpus)
	require.NoError(t, listener.SetReadDeadline(time.Now()))
	for {
		_, err := listener.ReadRecords()
		if err != nil {
			require.ErrorIs(t, err, os.ErrDeadlineExceeded)
			break
		}
	}
	require.NoError(t, listener.SetReadDeadline(time.Time{}))

	// Other processes on the subscribed CPU can exit while the read is pending.
	pending := test.Start(t, func() error {
		for {
			_, err := listener.ReadRecords()
			if err != nil {
				return err
			}
		}
	})
	require.NoError(t, listener.Close())
	require.ErrorIs(t, test.Receive(t, pending), os.ErrClosed)
	require.ErrorIs(t, listener.Close(), os.ErrClosed)
	require.ErrorIs(t, listener.SetReadDeadline(time.Time{}), os.ErrClosed)
}

func TestTaskstatsRejectedRegistrationReleasesSocketOnClose(t *testing.T) {
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	cpus, err := sched.NewCPUSet(test.UnavailableAffinityCPU)
	require.NoError(t, err)

	before := test.Descriptors(t)
	listener, err := taskstats.Open(cpus)
	if err == nil {
		err = listener.Subscribe()
		require.NoError(t, listener.Close())
	}
	require.Equal(t, before, test.Descriptors(t), "rejected registration releases the socket on Close")

	if options.Profile == "namespaces" && options.Required() {
		require.ErrorIs(t, err, test.ErrRange, "register a CPU outside the kernel's supported CPU set")
		return
	}
	if !test.InInitialNetworkNamespace(t) {
		require.ErrorIs(t, err, os.ErrInvalid)
		return
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("kernel does not expose the TASKSTATS family")
	}
	if errors.Is(err, test.ErrOperationNotPermitted) {
		return
	}
	require.ErrorIs(t, err, test.ErrRange)
}

func TestTaskstatsLostRegistrationAckRollsBack(t *testing.T) {
	_, cpus := taskstatsCPU(t)
	// Establish that this runner can register and remove the chosen CPU mask.
	probe := listenForTaskstats(t, cpus)
	require.NoError(t, probe.Close())

	before := test.Descriptors(t)
	listener, err := taskstats.Open(cpus)
	require.NoError(t, err)
	test.Cleanup(t, listener)
	fd := test.NewDescriptor(t, before)
	input := test.NotifyNetlinkInput(t, fd)
	test.DropNetlinkAcknowledgements(t, fd)
	removeFilter := sync.OnceFunc(func() { test.RemoveSocketFilter(t, fd) })
	t.Cleanup(removeFilter)

	pending := test.Start(t, listener.Subscribe)
	// Only exit data can signal input while the kernel filters out ACKs.
	// A short-lived child on the registered CPU proves registration took effect.
	deadline := time.Now().Add(3 * time.Second)
awaitDelivery:
	for {
		test.ExitOnCPU(t, cpus)
		select {
		case <-input:
			break awaitDelivery
		default:
			require.True(t, time.Now().Before(deadline), "registered socket receives exit data while ACKs are filtered")
		}
	}
	removeFilter()
	require.ErrorIs(t, test.Receive(t, pending), os.ErrDeadlineExceeded)

	// Keep the same socket open to observe the result of the rollback.
	test.ExitOnCPU(t, cpus)
	require.False(t, test.NetlinkInputPending(t, fd), "an exit after rollback must leave the socket empty")
	require.NoError(t, listener.Subscribe(), "confirmed rollback permits a new registration")
}

func TestTaskstatsCloseRetriesRejectedRemoval(t *testing.T) {
	_, cpus := taskstatsCPU(t)
	before := test.Descriptors(t)
	listener := listenForTaskstats(t, cpus)
	fd := test.NewDescriptor(t, before)

	test.LockedThread(t, func() {
		sets, err := capability.Current()
		require.NoError(t, err)
		sets.Effective &^= capability.NetAdmin
		require.NoError(t, capability.SetCurrent(sets))
		require.ErrorIs(t, listener.Close(), test.ErrOperationNotPermitted)
	})
	require.Equal(t, fd, test.NewDescriptor(t, before), "unconfirmed removal retains the socket")
	_, err := listener.ReadRecords()
	require.ErrorIs(t, err, os.ErrClosed)
	require.NoError(t, listener.Close(), "retry with the registration privileges")
	require.Equal(t, before, test.Descriptors(t))
}

func taskstatsCPU(t *testing.T) (int, sched.CPUSet) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		t.Skip("live taskstats exit delivery requires profile=namespaces")
	}

	if !test.InInitialNetworkNamespace(t) {
		require.False(t, options.Required(), "live taskstats requires the initial network namespace")
		t.Skip("live taskstats requires the initial network namespace")
	}

	allowed := test.ThreadAffinity(t, int(sched.CurrentThreadID()))
	require.NotEmpty(t, allowed, "one permitted online CPU is required")
	cpus, err := sched.NewCPUSet(allowed[0])
	require.NoError(t, err)
	return allowed[0], cpus
}

func listenForTaskstats(t *testing.T, cpus sched.CPUSet) *taskstats.Listener {
	t.Helper()
	listener, err := taskstats.Open(cpus)
	if err == nil {
		test.Cleanup(t, listener)
		err = listener.Subscribe()
	}
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, test.ErrOperationNotPermitted) {
		options, optionsErr := testenv.FromEnvironment()
		require.NoError(t, optionsErr)
		reason := "taskstats registration requires CONFIG_TASKSTATS and initial user namespace CAP_NET_ADMIN"
		require.False(t, options.Required(), "%s: %v", reason, err)
		t.Skipf("%s: %v", reason, err)
	}
	require.NoError(t, err)
	return listener
}
