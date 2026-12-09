//go:build linux

package cgroup_test

import (
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestParsePressureRetainsStallClassesAndExtensions(t *testing.T) {
	text := "full total=18446744073709551615 avg300=3.21 extra=429.5 avg10=0.25 avg60=1.50\n" +
		"some avg10=100.00 avg60=20.01 avg300=5.00 total=300\n" +
		"future avg10=0.00 avg60=0.00 avg300=0.00 total=200\n"

	stats, err := cgroup.ParsePressure([]byte(text))
	require.NoError(t, err)
	require.Equal(t, map[string]cgroup.PressureStall{
		"full": {
			Avg10: 0.25, Avg60: 1.50, Avg300: 3.21, TotalMicroseconds: math.MaxUint64,
			Other: map[string]string{"extra": "429.5"},
		},
		"some":   {Avg10: 100, Avg60: 20.01, Avg300: 5, TotalMicroseconds: 300, Other: map[string]string{}},
		"future": {TotalMicroseconds: 200, Other: map[string]string{}},
	}, stats)
}

func TestParsePressurePreservesMissingStallClass(t *testing.T) {
	stats, err := cgroup.ParsePressure([]byte("full avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"))
	require.NoError(t, err)
	require.Contains(t, stats, "full")
	require.NotContains(t, stats, "some")
}

func TestParsePressureRejectsMalformedSnapshots(t *testing.T) {
	const row = "some avg10=1.00 avg60=0.00 avg300=42.00 total=300"
	for _, scenario := range []struct {
		name, text string
	}{
		{name: "empty"},
		{name: "duplicate class", text: row + "\n" + row},
		{name: "duplicate field", text: row + " total=500"},
		{name: "malformed field", text: row + " other"},
		{name: "empty extension", text: row + " other="},
		{name: "required average absent", text: "full avg10=0.00 avg300=0.00 total=0"},
		{name: "average above 100", text: "full avg10=0.00 avg60=100.01 avg300=0.00 total=1"},
		{name: "nondecimal average", text: "full avg10=0.00 avg60=NaN avg300=0.00 total=1"},
		{name: "total overflows", text: "full avg10=0.00 avg60=0.00 avg300=0.00 total=18446744073709551616"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			stats, err := cgroup.ParsePressure([]byte(scenario.text))
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, stats)
		})
	}
}

func TestCPUPressureAccountsRunnableTasksSharingOneCPU(t *testing.T) {
	leaf := test.DelegatedCgroup(t)
	effective := test.Value(t, leaf.EffectiveCPUs)
	require.NotEmpty(t, effective)
	cpu := effective[0].First
	require.NoError(t, leaf.SetCPUs(cgroup.IDSet{{First: cpu, Last: cpu}}))
	before := test.Value(t, leaf.CPUPressure)
	require.Contains(t, before, "some")
	firstCtx, first := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	firstInput := test.StartCgroupWorkload(t, first)
	secondCtx, second := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	secondInput := test.StartCgroupWorkload(t, second)
	require.NoError(t, leaf.AddProcess(first.Process.Pid))
	require.NoError(t, leaf.AddProcess(second.Process.Pid))

	_, err := io.WriteString(firstInput, "\n")
	require.NoError(t, err)
	_, err = io.WriteString(secondInput, "\n")
	require.NoError(t, err)
	require.NoError(t, first.Wait())
	require.NoError(t, firstCtx.Err())
	require.NoError(t, second.Wait())
	require.NoError(t, secondCtx.Err())

	after := test.Value(t, leaf.CPUPressure)
	require.Greater(t, after["some"].TotalMicroseconds, before["some"].TotalMicroseconds)
}

func TestMemoryPressureReadsDelegatedSnapshot(t *testing.T) {
	leaf := test.DelegatedCgroup(t)

	stats, err := leaf.MemoryPressure()
	require.NoError(t, err)
	require.Contains(t, stats, "some")
	require.Contains(t, stats, "full")
}

func TestIOPressureReadsDelegatedSnapshot(t *testing.T) {
	leaf := test.DelegatedCgroup(t)

	stats, err := leaf.IOPressure()
	require.NoError(t, err)
	require.Contains(t, stats, "some")
	require.Contains(t, stats, "full")
}

func TestIRQPressurePreservesKernelAvailability(t *testing.T) {
	leaf, path := test.DelegatedCgroupWithPath(t)
	_, nativeErr := test.ReadCgroupControl(path, "irq.pressure")

	stats, err := leaf.IRQPressure()
	switch {
	case errors.Is(nativeErr, test.ErrNotExist):
		require.ErrorIs(t, err, test.ErrNotExist)
		require.Nil(t, stats)
	case errors.Is(nativeErr, test.ErrNotSupported):
		require.ErrorIs(t, err, test.ErrNotSupported)
		require.Nil(t, stats)
	default:
		require.NoError(t, nativeErr)
		require.NoError(t, err)
		require.Contains(t, stats, "full")
		require.NotContains(t, stats, "some")
	}
}

func TestWatchPressureObservesCPUStalls(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.CPU)
	quota := cgroup.CPUBandwidth{Quota: 10 * time.Millisecond, Period: 50 * time.Millisecond}
	require.NoError(t, leaf.SetCPUMax(quota))
	firstWatch, err := leaf.WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 2*time.Second)
	require.NoError(t, err)
	test.Cleanup(t, firstWatch)
	secondWatch, err := leaf.WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 2*time.Second)
	require.NoError(t, err, "the same pressure file must support independent triggers")
	test.Cleanup(t, secondWatch)

	firstCtx, first := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	firstInput := test.StartCgroupWorkload(t, first)
	secondCtx, second := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	secondInput := test.StartCgroupWorkload(t, second)
	require.NoError(t, leaf.AddProcess(first.Process.Pid))
	require.NoError(t, leaf.AddProcess(second.Process.Pid))
	require.NoError(t, leaf.Close())

	_, err = io.WriteString(firstInput, "\n")
	require.NoError(t, err)
	_, err = io.WriteString(secondInput, "\n")
	require.NoError(t, err)
	require.NoError(t, firstWatch.Wait(5*time.Second), "the first trigger should report CPU stalls after Group.Close")
	require.NoError(t, firstWatch.Close())
	require.NoError(t, secondWatch.Wait(5*time.Second), "closing one trigger must leave the other notification available")
	require.NoError(t, first.Wait())
	require.NoError(t, firstCtx.Err())
	require.NoError(t, second.Wait())
	require.NoError(t, secondCtx.Err())
}

func TestWatchPressureExpiresAndCloseInterruptsWaiting(t *testing.T) {
	leaf := test.DelegatedCgroup(t)
	before := test.Descriptors(t)
	watcher, err := leaf.WatchPressure(cgroup.Memory, cgroup.PressureFull, time.Millisecond, 2*time.Second)
	require.NoError(t, err)
	test.Cleanup(t, watcher)

	require.ErrorIs(t, watcher.Wait(0), os.ErrDeadlineExceeded)
	const timeout = 20 * time.Millisecond
	started := time.Now()
	require.ErrorIs(t, watcher.Wait(timeout), os.ErrDeadlineExceeded)
	require.GreaterOrEqual(t, time.Since(started), timeout, "the quiet watcher must honor the wait budget")

	waited := make(chan error, 2)
	for range 2 {
		go func() {
			waited <- watcher.Wait(-1)
		}()
	}
	test.Pending(t, waited)
	require.NoError(t, watcher.Close())
	require.Equal(t, before, test.Descriptors(t), "Close must release both watcher descriptors before returning")
	for range 2 {
		require.ErrorIs(t, test.Receive(t, waited), os.ErrClosed)
	}
	require.ErrorIs(t, watcher.Wait(0), os.ErrClosed)
	require.ErrorIs(t, watcher.Close(), os.ErrClosed)
}

func TestWatchPressureCanRetryCloseAfterDeniedWake(t *testing.T) {
	group := test.DelegatedCgroupProcess(t)
	if group == nil {
		return
	}
	test.RecordChildCoverage(t)

	before := test.Descriptors(t)
	watcher, err := group.WatchPressure(cgroup.Memory, cgroup.PressureFull, time.Millisecond, 2*time.Second)
	require.NoError(t, err)
	test.Cleanup(t, watcher)
	started := make(chan int, 1)
	waited := make(chan error, 1)
	go func() {
		started <- test.LockThread()
		waited <- watcher.Wait(-1)
	}()
	thread := test.Receive(t, started)
	test.WaitForThreadPoll(t, thread)

	var closeErr error
	test.LockedThread(t, func() {
		test.RefuseWrites(t, test.ErrPermissionDenied)
		closeErr = watcher.Close()
	})
	require.ErrorIs(t, closeErr, test.ErrPermissionDenied)
	require.ErrorIs(t, watcher.Wait(0), os.ErrDeadlineExceeded, "the quiet watcher must still accept waits")
	test.Pending(t, waited)

	require.NoError(t, watcher.Close())
	require.ErrorIs(t, test.Receive(t, waited), os.ErrClosed)
	require.Equal(t, before, test.Descriptors(t), "a successful retry must release both descriptors")
	require.ErrorIs(t, watcher.Close(), os.ErrClosed)
}

func TestWatchPressureLeavesEpollWatchCountUnchanged(t *testing.T) {
	group := test.DelegatedCgroupProcess(t)
	if group == nil {
		return
	}
	test.RecordChildCoverage(t)

	before := test.EpollWatchCount(t)
	watcher, err := group.WatchPressure(cgroup.Memory, cgroup.PressureFull, time.Millisecond, 2*time.Second)
	require.NoError(t, err)
	test.Cleanup(t, watcher)
	require.Equal(t, before, test.EpollWatchCount(t), "an active pressure watcher must not consume an epoll watch")
}

func TestWatchPressurePreservesKernelRejections(t *testing.T) {
	leaf, path := test.DelegatedCgroupWithPath(t)
	before := test.Descriptors(t)
	watcher, err := leaf.WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 11*time.Second)
	test.NoResource(t, watcher, err, test.ErrInvalidArgument)
	require.Equal(t, before, test.Descriptors(t), "a rejected kernel write must release its descriptor")

	t.Run("no write access", func(t *testing.T) {
		test.MakeCgroupControlReadOnly(t, filepath.Join(path, "io.pressure"))
		watcher, err := leaf.WatchPressure(cgroup.IO, cgroup.PressureSome, time.Millisecond, 2*time.Second)
		test.NoResource(t, watcher, err, test.ErrPermissionDenied)
	})
}

func TestWatchPressureReportsRemovedSource(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "watched")
	watcher, err := leaf.WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 2*time.Second)
	require.NoError(t, err)
	test.Cleanup(t, watcher)

	require.NoError(t, parent.Remove("watched"))
	require.ErrorIs(t, watcher.Wait(0), test.ErrIO)
	reopened, err := leaf.WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 2*time.Second)
	test.NoResource(t, reopened, err, os.ErrNotExist)
}

func TestWatchPressureValidatesArgumentsBeforeGroupState(t *testing.T) {
	group := test.CurrentCgroup(t)
	require.NoError(t, group.Close())
	for _, scenario := range []struct {
		name     string
		resource cgroup.Controller
		class    cgroup.PressureClass
		stall    time.Duration
		window   time.Duration
	}{
		{name: "unsupported resource", resource: cgroup.PIDs, class: cgroup.PressureSome, stall: time.Millisecond, window: 2 * time.Second},
		{name: "unknown class", resource: cgroup.CPU, class: "unknown", stall: time.Millisecond, window: 2 * time.Second},
		{name: "zero stall", resource: cgroup.CPU, class: cgroup.PressureSome, window: 2 * time.Second},
		{name: "negative stall", resource: cgroup.CPU, class: cgroup.PressureSome, stall: -time.Millisecond, window: 2 * time.Second},
		{name: "stall exceeds window", resource: cgroup.CPU, class: cgroup.PressureSome, stall: time.Second, window: time.Millisecond},
		{name: "fractional stall", resource: cgroup.CPU, class: cgroup.PressureSome, stall: time.Microsecond + 1, window: 2 * time.Second},
		{name: "fractional window", resource: cgroup.CPU, class: cgroup.PressureSome, stall: time.Millisecond, window: 2*time.Second + 1},
		{name: "window overflows", resource: cgroup.CPU, class: cgroup.PressureSome, stall: time.Millisecond, window: (1 << 32) * time.Microsecond},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			watcher, err := group.WatchPressure(scenario.resource, scenario.class, scenario.stall, scenario.window)
			test.NoResource(t, watcher, err, os.ErrInvalid)
		})
	}

	watcher, err := group.WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 2*time.Second)
	test.NoResource(t, watcher, err, os.ErrClosed)
}

func TestZeroPressureWatcherRejectsOperations(t *testing.T) {
	watcher, err := new(cgroup.Group).WatchPressure(cgroup.CPU, cgroup.PressureSome, time.Millisecond, 2*time.Second)
	test.NoResource(t, watcher, err, os.ErrInvalid)

	var zero cgroup.PressureWatcher
	require.ErrorIs(t, zero.Wait(0), os.ErrInvalid)
	require.ErrorIs(t, zero.Close(), os.ErrInvalid)
}
