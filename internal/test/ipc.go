//go:build linux

package test

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// IPCNamespace reexecutes a test in a private IPC namespace using the selected
// IPC profile. Only the bounded child may create IPC objects.
func IPCNamespace(t *testing.T) bool {
	t.Helper()
	const prefix = "ipc-isolated="
	if parent, isolated := strings.CutPrefix(os.Args[len(os.Args)-1], prefix); isolated {
		RecordChildCoverage(t)
		require.NotEqual(t, parent, IPCNamespaceID(t), "child must have a private IPC namespace")
		unix.Umask(0o077)
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "ipc" {
		t.Skip("live IPC operations require profile=ipc")
	}
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}

	parent := IPCNamespaceID(t)
	ctx, command := Command(t, t.Name(), "-test.v", "--", prefix+parent)
	attributes, err := testenv.IPCNamespaceSysProcAttr()
	require.NoError(t, err)
	command.SysProcAttr = attributes
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "isolated IPC test exceeded its time bound")
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "--- PASS: "+t.Name()+" (")
	require.Equal(t, parent, IPCNamespaceID(t), "parent IPC namespace must remain unchanged")
	t.Log(string(output))
	return false
}

// IPCNamespaceID reads the kernel identity of the calling process's IPC namespace.
func IPCNamespaceID(t *testing.T) string {
	t.Helper()
	identity, err := os.Readlink("/proc/self/ns/ipc")
	require.NoError(t, err)
	return identity
}

// IPCUmask applies a test umask inside a disposable IPC test child.
func IPCUmask(t *testing.T, mask int) {
	t.Helper()
	previous := unix.Umask(mask)
	t.Cleanup(func() {
		unix.Umask(previous)
	})
}

// WaitForQueueReceive observes a fixture thread blocking in mq_timedreceive
// on the given descriptor.
func WaitForQueueReceive(t *testing.T, threadID, fd int) {
	t.Helper()
	waitForQueueOperation(t, threadID, fd, unix.SYS_MQ_TIMEDRECEIVE, "receive")
}

// WaitForQueueSend observes a fixture thread blocking in mq_timedsend on fd.
func WaitForQueueSend(t *testing.T, threadID, fd int) {
	t.Helper()
	waitForQueueOperation(t, threadID, fd, unix.SYS_MQ_TIMEDSEND, "send")
}

func waitForQueueOperation(t *testing.T, threadID, identifier, number int, operation string) {
	t.Helper()
	path := "/proc/self/task/" + strconv.Itoa(threadID) + "/syscall"
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}

		fields := strings.Fields(string(data))
		if len(fields) < 2 || fields[0] != strconv.Itoa(number) {
			return false
		}

		argument, err := strconv.ParseInt(fields[1], 0, 64)
		return err == nil && argument == int64(identifier)
	}, 5*time.Second, time.Millisecond, "%s must be waiting in the kernel", operation)
}
