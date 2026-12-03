//go:build linux

package test

import (
	"os"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/alexfalkowski/go-linux/v2/uring"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// IOUringSetupSyscall identifies queue setup for native prerequisite denial tests.
const IOUringSetupSyscall = unix.SYS_IO_URING_SETUP

// RefuseIOUringEnter denies enter on a locked thread in an IOUringProcess child.
func RefuseIOUringEnter(t *testing.T) {
	t.Helper()
	require.Equal(t, "io-uring-isolated", os.Args[len(os.Args)-1])
	filter := SeccompErrnoFilter(t, unix.SYS_IO_URING_ENTER, unix.EACCES)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// RefuseIOUringRegister denies register on a locked thread in an IOUringProcess child.
func RefuseIOUringRegister(t *testing.T) {
	t.Helper()
	require.Equal(t, "io-uring-isolated", os.Args[len(os.Args)-1])
	filter := SeccompErrnoFilter(t, unix.SYS_IO_URING_REGISTER, unix.EACCES)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// RefuseIOUringEntriesUnmap rejects munmap of the SQE array on this locked
// child thread. A basic SQE is 64 bytes and the test uses a power-of-two depth.
func RefuseIOUringEntriesUnmap(t *testing.T, depth uint32) {
	t.Helper()
	require.Equal(t, "io-uring-isolated", os.Args[len(os.Args)-1])
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_MUNMAP, Jf: 3},
		{Code: seccomp.LoadWord, K: seccomp.ArgumentsOffset + 8},
		{Code: seccomp.JumpEqual, K: 64 * depth, Jf: 1},
		{Code: seccomp.Return, K: uint32(seccomp.Errno) | uint32(unix.EACCES)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// IOUringMappingCount counts the live ring mappings independently through procfs.
func IOUringMappingCount(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile("/proc/self/maps")
	require.NoError(t, err)
	return strings.Count(string(data), "[io_uring]")
}

// RequireIOUring checks the selected profile, runner, and I/O prerequisites.
func RequireIOUring(t *testing.T, coverage testenv.IOUringCoverage) {
	t.Helper()

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "uring" {
		t.Skip("live io_uring scenarios require profile=uring")
	}

	options.IOUringCoverage = coverage
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}

// IOUringQueue opens a test-owned queue under the selected io_uring profile.
func IOUringQueue(t *testing.T, depth int, coverage testenv.IOUringCoverage) *uring.Queue {
	t.Helper()
	RequireIOUring(t, coverage)

	queue, err := uring.New(depth)
	require.NoError(t, err)
	Cleanup(t, queue)
	return queue
}

// IOUringProcess confines blocking or descriptor-exhaustion cases to a
// subprocess with the repository's standard timeout.
func IOUringProcess(t *testing.T, coverage testenv.IOUringCoverage) bool {
	t.Helper()
	RequireIOUring(t, coverage)
	const marker = "io-uring-isolated"
	if os.Args[len(os.Args)-1] == marker {
		RecordChildCoverage(t)
		return true
	}

	ctx, command := Command(t, t.Name(), "--", marker)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", output)
	return false
}
