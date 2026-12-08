//go:build linux

package test

import (
	"bytes"
	"os"
	"syscall"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// UtilizationClampPrerequisite identifies a kernel built without task utilization clamps.
const UtilizationClampPrerequisite = "task utilization clamps require CONFIG_UCLAMP_TASK"

// SchedulingProcess runs the named test in a bounded subprocess with its own
// process group. Only the subprocess should change scheduling or I/O priority.
func SchedulingProcess(t *testing.T) bool {
	t.Helper()
	const marker = "scheduling-isolated"
	if os.Args[len(os.Args)-1] == marker {
		return true
	}

	ctx, command := Command(t, t.Name(), "-test.v", "--", marker)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "scheduling scenario exceeded its time bound")
	require.NoError(t, err, "%s", output)
	if bytes.Contains(output, []byte(UtilizationClampPrerequisite)) {
		options, err := testenv.FromEnvironment()
		require.NoError(t, err)
		require.False(t, options.Required(), UtilizationClampPrerequisite)
		t.Skip(UtilizationClampPrerequisite)
	}
	t.Log(string(output))
	return false
}

// RequireRealtimeScheduling selects the privileged scheduler profile. Missing
// prerequisites fail a required run before a test changes the current thread.
func RequireRealtimeScheduling(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "sched" {
		t.Skip("real-time scheduling scenarios require profile=sched")
	}

	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}

// LimitRealtimeCPU bounds the time that the isolated process can run a
// real-time thread continuously without blocking. The hard limit is 100 ms.
func LimitRealtimeCPU(t *testing.T) {
	t.Helper()
	require.Equal(t, os.Getpid(), unix.Getpgrp(), "real-time limit requires a private process group")

	var limit unix.Rlimit
	require.NoError(t, unix.Getrlimit(unix.RLIMIT_RTTIME, &limit))
	limit.Max = min(limit.Max, 100_000)
	limit.Cur = min(limit.Cur, limit.Max)
	require.NoError(t, unix.Setrlimit(unix.RLIMIT_RTTIME, &limit))
}

// ThreadSchedulingPolicy independently observes the CPU policy, masking the
// reset-on-fork bit returned by the legacy scheduler syscall.
func ThreadSchedulingPolicy(t *testing.T, thread int) uintptr {
	t.Helper()
	policy, _, errno := unix.Syscall(unix.SYS_SCHED_GETSCHEDULER, uintptr(thread), 0, 0)
	require.Zero(t, errno)
	return policy &^ unix.SCHED_RESET_ON_FORK
}

// ThreadNice independently reads the thread's nice value through getpriority.
func ThreadNice(t *testing.T, thread int) int {
	t.Helper()
	value, err := unix.Getpriority(unix.PRIO_PROCESS, thread)
	require.NoError(t, err)
	return 20 - value
}

// ThreadIOPriority returns the raw kernel I/O priority encoding for a TID.
func ThreadIOPriority(t *testing.T, thread int) uintptr {
	t.Helper()
	value, _, errno := unix.Syscall(unix.SYS_IOPRIO_GET, 1, uintptr(thread), 0)
	require.Zero(t, errno)
	return value
}

// NativeIOBestEffort6Hint2 encodes best-effort class, level 6, and hint 2.
const NativeIOBestEffort6Hint2 uintptr = 0x4016

// NativeIOBestEffort2 encodes best-effort class and level 2.
const NativeIOBestEffort2 uintptr = 0x4002

// NativeIOIdle encodes idle class.
const NativeIOIdle uintptr = 0x6000

// NativeIORealTime3 encodes real-time class and level 3.
const NativeIORealTime3 uintptr = 0x2003
