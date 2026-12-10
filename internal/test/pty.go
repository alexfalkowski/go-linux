//go:build linux

package test

import (
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/pty"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// BecomeSessionLeader starts a session without a controlling terminal in a
// disposable child process.
func BecomeSessionLeader(t *testing.T) {
	t.Helper()

	session, err := unix.Setsid()
	require.NoError(t, err)
	require.Equal(t, os.Getpid(), session)
}

// ControllingTerminalError reports the result of opening the caller's /dev/tty.
func ControllingTerminalError(t *testing.T) error {
	t.Helper()

	terminal, err := os.Open("/dev/tty")
	if err != nil {
		return err
	}
	Cleanup(t, terminal)
	return nil
}

// AttachTerminal routes the child's stdin and stdout to its controlling terminal.
func AttachTerminal(command *exec.Cmd, slave *os.File) {
	command.Stdin = slave
	command.Stdout = slave
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
}

// TerminalSession observes the kernel session that owns the controlling terminal.
func TerminalSession(t *testing.T, terminal *os.File) int {
	t.Helper()

	session, err := unix.IoctlGetInt(FileDescriptor(t, terminal), unix.TIOCGSID)
	require.NoError(t, err)
	return session
}

// TerminalSize reads the kernel's recorded terminal dimensions.
func TerminalSize(t *testing.T, terminal *os.File) pty.Size {
	t.Helper()

	size, err := unix.IoctlGetWinsize(FileDescriptor(t, terminal), unix.TIOCGWINSZ)
	require.NoError(t, err)
	return pty.Size{Rows: size.Row, Columns: size.Col, WidthPixels: size.Xpixel, HeightPixels: size.Ypixel}
}
