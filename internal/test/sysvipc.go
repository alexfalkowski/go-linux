//go:build linux

package test

import (
	"os"
	"os/signal"
	"strconv"
	"strings"
	"testing"
	"unsafe"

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
	data, err := os.ReadFile("/proc/sysvipc/msg")
	require.NoError(t, err)
	_, rows, ok := strings.Cut(string(data), "\n")
	require.True(t, ok, "expected a header in /proc/sysvipc/msg")
	ids := []int32{}
	for row := range strings.Lines(rows) {
		fields := strings.Fields(row)
		require.Len(t, fields, 14)
		id, err := strconv.ParseInt(fields[1], 10, 32)
		require.NoError(t, err)
		ids = append(ids, int32(id))
	}
	return ids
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
	t.Cleanup(func() { signal.Stop(interrupts) })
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
