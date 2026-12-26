//go:build linux

package test

import (
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/alexfalkowski/go-linux/v7/sysvipc"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// SystemVMessageLimit reads the current IPC namespace's per-message size limit.
func SystemVMessageLimit(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile("/proc/sys/kernel/msgmax")
	require.NoError(t, err)
	limit, err := strconv.Atoi(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	require.Positive(t, limit)
	return limit
}

// SystemVQueueIDs lists the kernel's queue IDs in the current IPC namespace.
func SystemVQueueIDs(t *testing.T) []int32 {
	t.Helper()
	return systemVIPCIDs(t, "/proc/sysvipc/msg", 14)
}

// SystemVSemaphoreIDs lists the kernel's set IDs in the current IPC namespace.
func SystemVSemaphoreIDs(t *testing.T) []int32 {
	t.Helper()
	return systemVIPCIDs(t, "/proc/sysvipc/sem", 10)
}

// SystemVSegmentIDs lists the kernel's segment IDs in the current IPC namespace.
func SystemVSegmentIDs(t *testing.T) []int32 {
	t.Helper()
	return systemVIPCIDs(t, "/proc/sysvipc/shm", 16)
}

// StartIPCPeer pins the calling test goroutine and starts a peer in its
// IPC namespace. The peer has its own timeout and dies with the launching
// thread if the outer fixture kills the test. Close input to release an EOF wait.
func StartIPCPeer(t *testing.T, role string, id int32) (*exec.Cmd, io.WriteCloser) {
	t.Helper()
	LockThread()
	_, command := Command(t, t.Name(), "-test.v", "-test.timeout=10s", "--", role, strconv.FormatInt(int64(id), 10), IPCNamespaceID(t))
	command.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	return command, StartWithInput(t, command)
}

// IPCPeerID reads the ID passed by StartIPCPeer for the selected peer role.
// It proves the worker is in its launcher's IPC namespace before using the ID.
func IPCPeerID(t *testing.T, role string) (int32, bool) {
	t.Helper()
	args := os.Args
	if len(args) < 3 || args[len(args)-3] != role {
		return 0, false
	}

	RecordChildCoverage(t)
	require.Equal(t, args[len(args)-1], IPCNamespaceID(t))
	id, err := strconv.ParseInt(args[len(args)-2], 10, 32)
	require.NoError(t, err)
	return int32(id), true
}

// RefuseSystemVSemaphoreRemoval denies only semctl IPC_RMID on the locked
// thread of an isolated IPC child. Indexed writes still reach the kernel.
func RefuseSystemVSemaphoreRemoval(t *testing.T) {
	t.Helper()
	const commandOffset = seccomp.ArgumentsOffset + 2*8
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_SEMCTL, Jf: 3},
		{Code: seccomp.LoadWord, K: commandOffset},
		{Code: seccomp.JumpEqual, K: unix.IPC_RMID, Jf: 1},
		{Code: seccomp.Return, K: uint32(seccomp.Errno) | uint32(unix.EPERM)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// RefuseSystemVSegmentControl denies shmctl on the calling thread. Use it
// only on a locked thread in an isolated test child.
func RefuseSystemVSegmentControl(t *testing.T) {
	t.Helper()
	filter := SeccompErrnoFilter(t, unix.SYS_SHMCTL, ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// RefuseSystemVDetach denies shmdt on the calling thread. Use it only on a
// locked thread in an isolated test child.
func RefuseSystemVDetach(t *testing.T) {
	t.Helper()
	filter := SeccompErrnoFilter(t, unix.SYS_SHMDT, ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// OversizedSemaphoreBatch reserves unreadable address space for one more
// operation than Linux's signed semopm limit can represent.
func OversizedSemaphoreBatch(t *testing.T) []sysvipc.SemaphoreOperation {
	t.Helper()
	const count = math.MaxInt32 + 1
	const size = int(unsafe.Sizeof(sysvipc.SemaphoreOperation{}))
	region := Anonymous(t, count*size, mmap.Options{Protection: mmap.NoAccess})
	first := (*sysvipc.SemaphoreOperation)(unsafe.Pointer(unsafe.SliceData(region.Bytes())))
	return unsafe.Slice(first, count)
}

// SendSystemVMessage sends a native queue record independently of the Go API.
func SendSystemVMessage(t *testing.T, id int32, messageType int64, payload string) {
	t.Helper()
	record := struct {
		Type int64
		Text [16]byte
	}{Type: messageType}
	require.LessOrEqual(t, len(payload), len(record.Text))
	copy(record.Text[:], payload)
	nativeID := uintptr(id) //nolint:gosec // The kernel reads the low 32 bits as a signed int.
	_, _, errno := unix.Syscall6(unix.SYS_MSGSND, nativeID, uintptr(unsafe.Pointer(&record)), uintptr(len(payload)), 0o4000, 0, 0)
	require.Zero(t, errno, "native msgsnd failed: %v", errno)
}

// WaitForSystemVReceive observes a thread blocked in msgrcv on the given ID.
func WaitForSystemVReceive(t *testing.T, thread, id int) {
	t.Helper()
	waitForQueueOperation(t, thread, id, unix.SYS_MSGRCV, "System V receive")
}

// WaitForSystemVSend observes a thread blocked in msgsnd on the given ID.
func WaitForSystemVSend(t *testing.T, thread, id int) {
	t.Helper()
	waitForQueueOperation(t, thread, id, unix.SYS_MSGSND, "System V send")
}

// NotifyIPCInterrupt installs a handled signal disposition for an isolated test.
func NotifyIPCInterrupt(t *testing.T) <-chan os.Signal {
	t.Helper()
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, unix.SIGUSR1)
	t.Cleanup(func() {
		signal.Stop(interrupts)
	})
	return interrupts
}

// UnblockIPCInterrupt permits the isolated test's locked receiver thread to
// handle SIGUSR1 even when the process inherited a mask that blocks it.
func UnblockIPCInterrupt(t *testing.T) {
	t.Helper()
	var signals unix.Sigset_t
	signals.Val[0] = 1 << (unix.SIGUSR1 - 1)
	require.NoError(t, unix.PthreadSigmask(unix.SIG_UNBLOCK, &signals, nil))
}

// InterruptIPCThread sends the signal selected by NotifyIPCInterrupt to one thread.
func InterruptIPCThread(t *testing.T, thread int) {
	t.Helper()
	require.NoError(t, unix.Tgkill(os.Getpid(), thread, unix.SIGUSR1))
}

func systemVIPCIDs(t *testing.T, path string, columns int) []int32 {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	_, rows, ok := strings.Cut(string(data), "\n")
	require.True(t, ok, "expected a header in %s", path)
	ids := []int32{}
	for row := range strings.Lines(rows) {
		fields := strings.Fields(row)
		require.Len(t, fields, columns)
		id, err := strconv.ParseInt(fields[1], 10, 32)
		require.NoError(t, err)
		ids = append(ids, int32(id))
	}
	return ids
}
