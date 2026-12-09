//go:build linux

package test

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// IOUringSetupSyscall identifies queue setup for native prerequisite denial tests.
const IOUringSetupSyscall = unix.SYS_IO_URING_SETUP

// DelayIOUringWorkers prevents io-wq from creating a worker for a new
// submitter. Linux retries EAGAIN briefly before canceling queued work.
// Use it only in a nonroot IOUringProcess child with its Go threads started.
func DelayIOUringWorkers(t *testing.T) func() {
	t.Helper()
	require.Equal(t, "io-uring-isolated", os.Args[len(os.Args)-1])
	require.NotZero(t, os.Getuid(), "RLIMIT_NPROC must apply to the child")

	var previous unix.Rlimit
	require.NoError(t, unix.Getrlimit(unix.RLIMIT_NPROC, &previous))
	require.NoError(t, unix.Setrlimit(unix.RLIMIT_NPROC, &unix.Rlimit{Cur: 1, Max: previous.Max}))
	return sync.OnceFunc(func() {
		require.NoError(t, unix.Setrlimit(unix.RLIMIT_NPROC, &previous))
	})
}

// IOUringWaitEntered observes a waiting thread inside its blocking enter,
// within the io-wq retry window used by DelayIOUringWorkers.
func IOUringWaitEntered(threadID int) bool {
	path := "/proc/self/task/" + strconv.Itoa(threadID) + "/syscall"
	deadline := time.Now().Add(10 * time.Millisecond)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}

		fields := strings.Fields(string(data))
		if len(fields) >= 5 && fields[0] == strconv.Itoa(unix.SYS_IO_URING_ENTER) && fields[2] == "0x0" && fields[3] == "0x1" && fields[4] == "0x1" {
			return true
		}

		time.Sleep(time.Millisecond)
	}
	return false
}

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

// LimitIOUringOpcodeProbes lets the kernel answer the original 15-record
// probe and leaves all other probe results empty. Use it on a locked thread
// in an IOUringProcess child to model unavailable fixed-vector opcodes.
func LimitIOUringOpcodeProbes(t *testing.T) {
	t.Helper()
	require.Equal(t, "io-uring-isolated", os.Args[len(os.Args)-1])
	const registerProbe = 8 // IORING_REGISTER_PROBE
	const originalRecords = 15
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_IO_URING_REGISTER, Jf: 5},
		{Code: seccomp.LoadWord, K: seccomp.ArgumentsOffset + 8},
		{Code: seccomp.JumpEqual, K: registerProbe, Jf: 3},
		{Code: seccomp.LoadWord, K: seccomp.ArgumentsOffset + 3*8},
		{Code: seccomp.JumpEqual, K: originalRecords, Jt: 1},
		// Return zero without populating the caller's opcode records.
		{Code: seccomp.Return, K: uint32(seccomp.Errno)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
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

// WaitForIOUringPoll waits for the ring's sole poll request to appear in the
// kernel's list of armed requests, where it can be canceled by ID.
func WaitForIOUringPoll(t *testing.T, ring int) {
	t.Helper()
	require.Eventually(t, func() bool {
		return strings.Contains(FDInfo(t, ring), "PollList:\n  op=")
	}, 5*time.Second, time.Millisecond, "poll request must be armed")
}

// RequireIOUringRegistrations checks the kernel's fixed file and buffer table sizes.
func RequireIOUringRegistrations(t *testing.T, ring, files, buffers int) {
	t.Helper()
	info := FDInfo(t, ring)
	require.Contains(t, info, "UserFiles:\t"+strconv.Itoa(files)+"\n")
	require.Contains(t, info, "UserBufs:\t"+strconv.Itoa(buffers)+"\n")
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
	return ioUringProcess(t, coverage, 1)
}

// IOUringWorkerLimitProcess retries in a fresh child if the worker limit
// prevents the Go runtime from creating an OS thread.
func IOUringWorkerLimitProcess(t *testing.T, coverage testenv.IOUringCoverage) bool {
	t.Helper()
	const maxAttempts = 3
	return ioUringProcess(t, coverage, maxAttempts)
}

func ioUringProcess(t *testing.T, coverage testenv.IOUringCoverage, maxAttempts int) bool {
	t.Helper()
	RequireIOUring(t, coverage)
	const marker = "io-uring-isolated"
	if os.Args[len(os.Args)-1] == marker {
		RecordChildCoverage(t)
		return true
	}

	for attempt := 1; ; attempt++ {
		ctx, command := Command(t, t.Name(), "--", marker)
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err())
		if err != nil {
			if attempt < maxAttempts && threadCreationLimited(string(output)) {
				t.Logf("retrying in a fresh child after child %d hit the OS thread limit", attempt)
				continue
			}
			require.NoError(t, err, "%s", output)
		}
		return false
	}
}

func threadCreationLimited(output string) bool {
	// The native Go runtime emits the ulimit hint only for clone EAGAIN.
	native := strings.Contains(output, "fatal error: newosproc") &&
		strings.Contains(output, "runtime: may need to increase max user processes (ulimit -u)")
	cgo := strings.Contains(output, "runtime/cgo: pthread_create failed: Resource temporarily unavailable")
	return native || cgo
}
