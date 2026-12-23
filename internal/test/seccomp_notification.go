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

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	notificationTarget     = "seccomp-notification-target"
	notificationFileTarget = "seccomp-notification-file-target"
)

// FcntlSyscall is the native fcntl syscall number for listener setup fixtures.
const FcntlSyscall = unix.SYS_FCNTL

// DupSyscall is the native dup syscall number for file injection fixtures.
const DupSyscall = unix.SYS_DUP

// PauseAtIoctl runs operation on a dedicated thread in a bounded test process.
// It returns once its ioctl is pending. Calling the returned function allows
// the kernel to execute the ioctl and waits for the operation to finish.
func PauseAtIoctl(t *testing.T, operation func() error) func() error {
	t.Helper()
	return pauseAtSyscall(t, unix.SYS_IOCTL, func() error {
		restore := blockNotificationSignals(t)
		defer restore()
		return operation()
	})
}

// NotificationProcess selects the seccomp notification lane and confines its
// listener-loading thread to a bounded supervisor process.
func NotificationProcess(t *testing.T) bool {
	t.Helper()
	RequireNotification(t)
	return SeccompProcess(t)
}

// RequireNotification selects tests that need the seccomp notification profile and kernel action.
func RequireNotification(t *testing.T) {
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
}

// NotificationFileSource opens a read-only source for a file injection test.
func NotificationFileSource(t *testing.T, content string) *os.File {
	t.Helper()
	path := t.TempDir() + "/source"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return OpenFile(t, path)
}

// RunNotificationTarget runs one intercepted syscall in the selected child.
func RunNotificationTarget(t *testing.T) {
	t.Helper()
	marker := os.Args[len(os.Args)-1]
	if marker != notificationTarget && marker != notificationFileTarget {
		return
	}

	threadID := LockThread()
	require.Equal(t, byte('!'), ChildMarker(t, os.Stdin))

	restore := blockNotificationSignals(t)
	defer restore()

	result := NotificationResult{ThreadID: threadID}
	if marker == notificationTarget {
		value, _, errno := unix.Syscall(unix.SYS_GETPGID, uintptr(os.Getpid()), 0, 0)
		result.Value = int64(value) //nolint:gosec // Interpret the native result as signed.
		result.Errno = errno
	} else {
		descriptor, err := DupMissingDescriptor()
		require.NoError(t, err)
		result.Value = int64(descriptor)
		flags, err := unix.FcntlInt(uintptr(descriptor), unix.F_GETFD, 0)
		require.NoError(t, err)
		result.CloseOnExec = flags&unix.FD_CLOEXEC != 0

		status, err := unix.FcntlInt(uintptr(descriptor), unix.F_GETFL, 0)
		require.NoError(t, err)
		result.PathOnly = status&unix.O_PATH != 0
		var data [3]byte
		count, err := unix.Read(descriptor, data[:])
		if result.PathOnly {
			require.ErrorIs(t, err, unix.EBADF)
		} else {
			require.NoError(t, err)
			result.FileContent = string(data[:count])
		}
		require.NoError(t, unix.Close(descriptor))
	}
	require.NoError(t, json.NewEncoder(os.Stdout).Encode(result))
}

// DupMissingDescriptor invokes dup with an invalid descriptor. A supervisor
// can intercept the call and supply an installed descriptor as its result.
func DupMissingDescriptor() (int, error) {
	return unix.Dup(-1)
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

// StartNotificationTarget installs the filter on a dedicated locked thread
// and synchronously starts the target from that thread. The thread retires
// before the caller invokes Receive, so target exit removes the last user.
func StartNotificationTarget(t *testing.T) (*seccomp.Listener, NotificationTarget) {
	t.Helper()
	return startNotificationTarget(t, notificationTarget, ProcessGroupSyscall, 0)
}

// StartNotificationFileTarget starts a bounded target that uses the file
// descriptor returned by an intercepted dup call.
func StartNotificationFileTarget(t *testing.T) (*seccomp.Listener, NotificationTarget) {
	t.Helper()
	return startNotificationTarget(t, notificationFileTarget, DupSyscall, 0)
}

// NotificationTarget holds the bounded child and its one-call fixture pipes.
type NotificationTarget struct {
	// Command owns the child process. Use it for the target identity or exit.
	Command *exec.Cmd
	input   *os.File
	output  *os.File
}

// Call lets the child invoke its intercepted syscall.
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

// NotificationResult carries the target's observed syscall registers.
type NotificationResult struct {
	// FileContent is what the target reads from the injected file after dup.
	FileContent string `json:"file_content,omitempty"`
	// Value is the signed syscall return value when Errno is zero.
	Value int64 `json:"value"`
	// Errno is the errno observed by the target, or zero for success.
	Errno unix.Errno `json:"errno"`
	// ThreadID is the target's independently observed Linux calling TID.
	ThreadID int `json:"thread_id"`
	// PathOnly reports O_PATH on the injected descriptor.
	PathOnly bool `json:"path_only,omitempty"`
	// CloseOnExec is the target's observed descriptor flag after dup.
	CloseOnExec bool `json:"close_on_exec,omitempty"`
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

func pauseAtSyscall(t *testing.T, number uint32, operation func() error) func() error {
	t.Helper()
	filter := SeccompSyscallFilter(t, number, uint32(seccomp.Notify))
	ready := make(chan ReadResult[*seccomp.Listener], 1)
	result := make(chan error, 1)
	go func() {
		defer close(result)
		LockThread()
		listener, err := filter.Listen(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges})
		if err != nil {
			ready <- ReadResult[*seccomp.Listener]{Err: err}
			return
		}

		ready <- ReadResult[*seccomp.Listener]{Value: listener}
		result <- operation()
	}()

	owner := Receive(t, ready)
	require.NoError(t, owner.Err)
	listener := owner.Value
	// Closing the listener releases the pending syscall if an assertion fails.
	t.Cleanup(func() {
		_ = Receive(t, result)
	})
	Cleanup(t, listener)
	request, err := listener.Receive()
	require.NoError(t, err)

	return func() error {
		t.Helper()
		require.NoError(t, listener.Continue(request.ID))
		err := Receive(t, result)
		require.NoError(t, listener.Close())
		return err
	}
}

// StartRestartableFileTarget selects pre-receipt restart for an intercepted dup.
func StartRestartableFileTarget(t *testing.T) (*seccomp.Listener, NotificationTarget) {
	t.Helper()
	return startNotificationTarget(t, notificationFileTarget, DupSyscall, seccomp.RestartBeforeReceive)
}

func startNotificationTarget(t *testing.T, marker string, number uint32, flags seccomp.LoadFlags) (*seccomp.Listener, NotificationTarget) {
	t.Helper()
	require.Equal(t, "seccomp-isolated", os.Args[len(os.Args)-1])
	_, command := Command(t, "TestNotificationTarget", "--", marker)
	reader, writer := Pipe(t)
	command.Stdin = reader
	filter := SeccompSyscallFilter(t, number, uint32(seccomp.Notify))

	var (
		listener *seccomp.Listener
		output   *os.File
	)
	threadID := LockedThread(t, func() {
		owner, err := filter.Listen(seccomp.Options{Flags: flags, Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges})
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

func blockNotificationSignals(t *testing.T) func() {
	t.Helper()
	// A handled signal can restart the intercepted syscall with a new ID
	// while the supervisor is still checking the first one. Keep this
	// fixture's single call pending. The parent can still kill the child.
	var blocked, previous unix.Sigset_t
	for i := range blocked.Val {
		blocked.Val[i] = ^blocked.Val[i]
	}
	require.NoError(t, unix.PthreadSigmask(unix.SIG_BLOCK, &blocked, &previous))
	return func() {
		require.NoError(t, unix.PthreadSigmask(unix.SIG_SETMASK, &previous, nil))
	}
}
