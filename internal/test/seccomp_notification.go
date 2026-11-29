//go:build linux

package test

import (
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const notificationTarget = "seccomp-notification-target"

// FcntlSyscall is the native fcntl syscall number for listener setup fixtures.
const FcntlSyscall = unix.SYS_FCNTL

// NotificationProcess selects the seccomp notification lane and confines its
// listener-loading thread to a bounded supervisor process.
func NotificationProcess(t *testing.T) bool {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "seccomp-notify" {
		t.Skip("seccomp notifications require profile=seccomp-notify")
	}
	available, err := seccomp.ActionAvailable(seccomp.Notify)
	require.NoError(t, err)
	if !available {
		const reason = "seccomp notifications require SECCOMP_RET_USER_NOTIF"
		require.False(t, options.Required(), reason)
		t.Skip(reason)
	}
	return SeccompProcess(t)
}

// NotificationTarget holds the bounded child and its one-call fixture pipes.
type NotificationTarget struct {
	// Command owns the child process. Use it for the target identity or exit.
	Command *exec.Cmd
	input   *os.File
	output  *os.File
}

// NotificationResult carries the target's observed syscall registers.
type NotificationResult struct {
	// Value is the signed syscall return value when Errno is zero.
	Value int64 `json:"value"`
	// Errno is the errno observed by the target, or zero for success.
	Errno unix.Errno `json:"errno"`
	// ThreadID is the target's independently observed Linux calling TID.
	ThreadID int `json:"thread_id"`
}

// StartNotificationTarget installs the filter on a dedicated locked thread
// and synchronously starts the target from that thread. The thread retires
// before the caller invokes Receive, so target exit removes the last user.
func StartNotificationTarget(t *testing.T) (*seccomp.Listener, NotificationTarget) {
	t.Helper()
	require.Equal(t, "seccomp-isolated", os.Args[len(os.Args)-1])
	_, command := Command(t, "TestNotificationTarget", "--", notificationTarget)
	reader, writer := Pipe(t)
	command.Stdin = reader
	filter := SeccompSyscallFilter(t, ProcessGroupSyscall, uint32(seccomp.Notify))

	var listener *seccomp.Listener
	var output *os.File
	threadID := LockedThread(t, func() {
		owner, err := filter.Listen(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges})
		require.NoError(t, err)
		listener = owner
		Cleanup(t, listener)

		output = CaptureCommand(t, command)
	})
	WaitForThreadExit(t, threadID)
	require.NotNil(t, output, "the filtered thread must start the target")
	require.NoError(t, reader.Close())
	return listener, NotificationTarget{Command: command, input: writer, output: output}
}

// Call lets the child invoke its intercepted getpgid syscall.
func (target NotificationTarget) Call(t *testing.T) {
	t.Helper()
	_, err := target.input.WriteString("!")
	require.NoError(t, err)
}

// Result reads the target's observation and reaps the child.
func (target NotificationTarget) Result(t *testing.T) NotificationResult {
	t.Helper()
	var result NotificationResult
	require.NoError(t, json.NewDecoder(target.output).Decode(&result))
	require.NoError(t, target.Command.Wait())
	return result
}

// RunNotificationTarget runs a single getpgid on the selected fixture child.
func RunNotificationTarget(t *testing.T) {
	t.Helper()
	if os.Args[len(os.Args)-1] != notificationTarget {
		return
	}

	threadID := LockThread()
	require.Equal(t, byte('!'), ChildMarker(t, os.Stdin))
	value, _, errno := unix.Syscall(unix.SYS_GETPGID, uintptr(os.Getpid()), 0, 0)
	result := NotificationResult{Value: int64(value), Errno: errno, ThreadID: threadID} //nolint:gosec // Interpret the native result as signed.
	require.NoError(t, json.NewEncoder(os.Stdout).Encode(result))
}

// StartNotificationReceive starts a listener receive and waits for its
// blocking ioctl before returning the result channel.
func StartNotificationReceive(t *testing.T, listener *seccomp.Listener) <-chan ReadResult[seccomp.Notification] {
	t.Helper()
	started := make(chan int, 1)
	received := StartRead(t, func() (seccomp.Notification, error) {
		started <- LockThread()
		return listener.Receive()
	})
	waitForNotificationReceive(t, Receive(t, started))
	return received
}

func waitForNotificationReceive(t *testing.T, threadID int) {
	t.Helper()
	path := "/proc/self/task/" + strconv.Itoa(threadID) + "/syscall"
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		fields := strings.Fields(string(data))
		if len(fields) < 3 || fields[0] != strconv.Itoa(unix.SYS_IOCTL) {
			return false
		}
		request, err := strconv.ParseUint(fields[2], 0, 64)
		return err == nil && request == unix.SECCOMP_IOCTL_NOTIF_RECV
	}, 5*time.Second, time.Millisecond, "receiver must enter the kernel before close")
}
