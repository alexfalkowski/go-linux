//go:build linux

package test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

const (
	supervisorChild    = "process-supervisor"
	namespaceInit      = "process-pid-init"
	orphanParent       = "process-orphan-parent"
	orphanChild        = "process-orphan"
	ptracePrerequisite = "trace-stop test requires permitted ptrace attach: "
)

// TerminateSignal is the signal used in the PID namespace forwarding test.
const TerminateSignal = syscall.SIGTERM

// ProcessSupervisor runs the current test in a bounded subprocess with its own
// children. Only the subprocess may change subreaper state or reap any child.
// A trace setup denial skips the parent test in optional runs and fails required runs.
func ProcessSupervisor(t *testing.T) bool {
	t.Helper()
	if os.Args[len(os.Args)-1] == supervisorChild {
		return true
	}

	ctx, command := Command(t, t.Name(), "-test.v", "--", supervisorChild)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "process supervisor exceeded its time bound")
	require.NoError(t, err, "process supervisor: %s", output)
	if _, reason, denied := strings.Cut(string(output), ptracePrerequisite); denied {
		options, err := testenv.FromEnvironment()
		require.NoError(t, err)
		detail, _, _ := strings.Cut(reason, "\n")
		require.False(t, options.Required(), "%s%s", ptracePrerequisite, detail)
		t.Skip(ptracePrerequisite + detail)
	}
	t.Log(string(output))
	return false
}

// MappedPIDNamespace configures child startup in private user and PID
// namespaces, mapping the caller's UID and GID to zero.
func MappedPIDNamespace() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
}

// PIDNamespaceInit runs the current test in a bounded mapped PID namespace.
// The child writes a byte to stdout when ready for the parent's SIGTERM.
func PIDNamespaceInit(t *testing.T) bool {
	t.Helper()
	if os.Args[len(os.Args)-1] == namespaceInit {
		return true
	}

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		t.Skip("PID namespace supervision requires profile=namespaces; add required=true to require its prerequisites")
	}

	ctx, command := Command(t, t.Name(), "--", namespaceInit)
	command.SysProcAttr = MappedPIDNamespace()

	reader, writer := Pipe(t)
	command.Stdout, command.Stderr = writer, writer
	if err := command.Start(); err != nil {
		if namespaceStartUnavailable(err) {
			reason := "profile=namespaces operation=clone(user,pid)+uid/gid-mapping; prerequisite=permitted namespaces/mappings/quota: " + err.Error()
			require.False(t, options.Required(), reason)
			t.Skip(reason)
		}
		require.NoError(t, err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})
	require.NoError(t, writer.Close())

	var ready [1]byte
	_, err = io.ReadFull(reader, ready[:])
	if err != nil || ready[0] != 1 {
		output, _ := io.ReadAll(reader)
		require.FailNowf(t, "PID namespace init did not announce readiness", "read=%v, output=%q%s", err, ready[:], output)
	}
	require.NoError(t, command.Process.Signal(TerminateSignal))

	output, err := io.ReadAll(reader)
	require.NoError(t, err, "PID namespace init output: %s", output)
	require.NoError(t, command.Wait(), "PID namespace init: %s", output)
	require.NoError(t, ctx.Err(), "PID namespace init exceeded its time bound")
	return false
}

// Orphan runs an intermediate child to start a worker. It returns after
// Cmd.Wait has reaped the intermediate child. The worker exits with the byte
// written to input, or on EOF or timeout if the supervisor fails.
func Orphan(t *testing.T) (pid int, input *os.File) {
	t.Helper()
	reader, writer := Pipe(t)
	ctx, command := Command(t, "TestOrphanFixture", "--", orphanParent)
	command.Stdin = reader
	command.Stderr = os.Stderr
	output, err := command.Output()
	require.NoError(t, ctx.Err(), "orphan parent exceeded its time bound")
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	pid, err = strconv.Atoi(strings.TrimSpace(string(output)))
	require.NoError(t, err, "orphan PID: %q", output)
	require.Positive(t, pid)
	return pid, writer
}

// OrphanFixture serves the intermediate process and worker roles for Orphan.
// The worker inherits only its input and the fixture error stream.
func OrphanFixture(t *testing.T) {
	t.Helper()
	switch os.Args[len(os.Args)-1] {
	case orphanParent:
		executable, err := os.Executable()
		require.NoError(t, err)
		args := []string{executable, "-test.run=^TestOrphanFixture$", "--", orphanChild}
		child, err := os.StartProcess(executable, args, &os.ProcAttr{Files: []*os.File{os.Stdin, nil, os.Stderr}})
		require.NoError(t, err)

		_, err = fmt.Fprintln(os.Stdout, child.Pid)
		require.NoError(t, err)
		require.NoError(t, child.Release())
		os.Exit(0)
	case orphanChild:
		time.AfterFunc(10*time.Second, func() {
			os.Exit(125)
		})
		var code [1]byte
		if _, err := io.ReadFull(os.Stdin, code[:]); err != nil {
			os.Exit(125)
		}
		os.Exit(int(code[0]))
	}
}

// Reexec replaces the current fixture process with the named test.
func Reexec(t *testing.T, marker string) {
	t.Helper()
	_, command := Command(t, t.Name(), "--", marker)
	require.NoError(t, unix.Exec(command.Path, command.Args, command.Environ()))
}

// ChildExitPending checks that the kernel has an exit status for the given
// child and leaves the zombie available for the scenario's reaper.
func ChildExitPending(t *testing.T, pid int) {
	t.Helper()
	var status unix.Siginfo
	require.NoError(t, unix.Waitid(unix.P_PID, pid, &status, unix.WEXITED|unix.WNOWAIT|unix.WNOHANG, nil))
	require.EqualValues(t, unix.SIGCHLD, status.Signo, "kernel must report an unreaped child exit")
}

// TraceChild attaches to a test-owned child and leaves its trace stop pending.
// Call from ProcessSupervisor and detach on the same locked OS thread.
func TraceChild(t *testing.T, child *os.Process) {
	t.Helper()
	LockThread()
	if err := unix.PtraceAttach(child.Pid); err != nil {
		denied := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES)
		if denied {
			t.Skipf("%s%v", ptracePrerequisite, err)
		}
		require.NoError(t, err, "attach to the test child")
	}

	const childTrapped = 4 // CLD_TRAPPED
	var status unix.Siginfo
	require.NoError(t, unix.Waitid(unix.P_PID, child.Pid, &status, unix.WSTOPPED|unix.WNOWAIT, nil))
	require.EqualValues(t, childTrapped, status.Code, "kernel must report the pending trace stop")
}

// DetachTrace detaches from and resumes a child stopped by TraceChild.
func DetachTrace(t *testing.T, child *os.Process) {
	t.Helper()
	require.NoError(t, unix.PtraceDetach(child.Pid))
}
