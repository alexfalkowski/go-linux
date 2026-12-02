//go:build linux

package test

import (
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"syscall"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// SetCgroupTargetRequest configures a conflicting placement on a command.
// The descriptor would be invalid if the request reached the kernel.
func SetCgroupTargetRequest(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: -1}
}

// SetCgroupChildCredentials makes the child use an explicit credential with
// the caller's IDs, or unprivileged IDs when running as root.
func SetCgroupChildCredentials(command *exec.Cmd) (int, int) {
	uid, gid := os.Geteuid(), os.Getegid()
	if uid == 0 {
		uid, gid = 65534, 65534
	}
	command.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid), Gid: uint32(gid), NoSetGroups: true,
		},
	}
	return uid, gid
}

// PauseAtClone3 runs start on a filtered thread in a bounded fixture process.
// It returns once the kernel has intercepted clone3. Calling the returned
// function continues the syscall and waits for the command-start result.
func PauseAtClone3(t *testing.T, start func() error) func() error {
	t.Helper()
	// Go holds a scheduler P in the raw fork syscall. Keep another P for
	// the listener and prevent a stop-the-world GC while fork is paused.
	runtime.GOMAXPROCS(max(2, runtime.GOMAXPROCS(0)))
	debug.SetGCPercent(-1)

	filter := SeccompSyscallFilter(t, unix.SYS_CLONE3, uint32(seccomp.Notify))
	ready := make(chan ReadResult[*seccomp.Listener], 1)
	started := make(chan error, 1)
	go func() {
		defer close(started)
		LockThread()
		listener, err := filter.Listen(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges})
		if err != nil {
			ready <- ReadResult[*seccomp.Listener]{Err: err}
			return
		}
		ready <- ReadResult[*seccomp.Listener]{Value: listener}
		started <- start()
	}()

	owner := Receive(t, ready)
	require.NoError(t, owner.Err)
	listener := owner.Value
	// Closing the listener releases a pending clone if an assertion fails.
	t.Cleanup(func() { _ = Receive(t, started) })
	Cleanup(t, listener)
	request, err := listener.Receive()
	require.NoError(t, err)

	return func() error {
		t.Helper()
		require.NoError(t, listener.Continue(request.ID))
		err := Receive(t, started)
		require.NoError(t, listener.Close())
		return err
	}
}

// CleanupCommand reaps a started command if a test stops before waiting for it.
func CleanupCommand(t *testing.T, command *exec.Cmd) {
	t.Helper()
	t.Cleanup(func() {
		if command.Process != nil && command.ProcessState == nil {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})
}
