//go:build linux

package test

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// FileChildNumber is the target descriptor for the first exec.Cmd.ExtraFiles entry.
const FileChildNumber = 3

// FileChildMode selects the child process's ptrace visibility.
type FileChildMode string

// DumpableFileChild leaves the fixture's native dumpable setting in effect.
const DumpableFileChild FileChildMode = "pidfd-file-child"

// NonDumpableFileChild clears the dumpable setting before announcing readiness.
const NonDumpableFileChild FileChildMode = "pidfd-nondumpable-file-child"

// RequireFileChildDuplication selects the namespace profile and checks whether
// Linux permits native file duplication from a separate, dumpable child.
func RequireFileChildDuplication(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "namespaces" {
		t.Skip("live pidfd file duplication requires profile=namespaces")
	}

	source := TempFile(t, 0)
	child, input, output := StartFileChild(t, source, DumpableFileChild)
	require.NoError(t, source.Close())
	process := Pidfd(t, child.Process.Pid, BlockingPidfd)

	duplicate, err := unix.PidfdGetfd(FileDescriptor(t, process), FileChildNumber, 0)
	if err != nil {
		unavailable := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS)
		if unavailable {
			require.False(t, options.Required(), "pidfd_getfd prerequisite for a dumpable child: %v", err)
			t.Skipf("pidfd_getfd unavailable for a dumpable child: %v", err)
		}
		require.NoError(t, err, "probe pidfd_getfd against a dumpable child")
	}

	require.NoError(t, unix.Close(duplicate))
	require.NoError(t, process.Close())
	require.NoError(t, input.Close())
	require.NoError(t, child.Wait())
	require.NoError(t, output.Close())
}

// StartFileChild runs the test binary's TestFileChild fixture. The child holds
// file open and copies its remaining contents to output when input is closed.
func StartFileChild(t *testing.T, file *os.File, mode FileChildMode) (*exec.Cmd, *os.File, *os.File) {
	t.Helper()
	_, command := Command(t, "TestFileChild", "--", string(mode))
	command.ExtraFiles = []*os.File{file}
	reader, input := Pipe(t)
	command.Stdin = reader
	output := CaptureCommand(t, command)
	require.NoError(t, reader.Close())
	require.Equal(t, byte(1), ChildMarker(t, output))
	return command, input, output
}

// RunFileChild serves the bounded StartFileChild fixture.
func RunFileChild(t *testing.T) {
	t.Helper()
	mode := FileChildMode(os.Args[len(os.Args)-1])
	switch mode {
	case DumpableFileChild:
	case NonDumpableFileChild:
		require.NoError(t, unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0))
	default:
		return
	}
	file := os.NewFile(FileChildNumber, "child-file")
	require.NotNil(t, file)

	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
	_, err = io.Copy(os.Stdout, file)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	os.Exit(0)
}

// DropPtraceCapability removes CAP_SYS_PTRACE from the current thread in the
// bounded fixture supervisor. The thread stays pinned until the test exits.
func DropPtraceCapability(t *testing.T) {
	t.Helper()
	require.Equal(t, "pidfd-ptrace-supervisor", os.Args[len(os.Args)-1])
	LockThread()

	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var sets [2]unix.CapUserData
	require.NoError(t, unix.Capget(&header, &sets[0]))
	const ptraceCapability = 1 << unix.CAP_SYS_PTRACE
	sets[0].Effective &^= ptraceCapability
	sets[0].Permitted &^= ptraceCapability
	require.NoError(t, unix.Capset(&header, &sets[0]))
}
