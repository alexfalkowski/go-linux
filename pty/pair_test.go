//go:build linux

package pty_test

import (
	"bufio"
	"bytes"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/pty"
	"github.com/stretchr/testify/require"
)

func TestOpenLeavesSessionWithoutControllingTerminal(t *testing.T) {
	const fixture = "pty-session-leader"
	if os.Args[len(os.Args)-1] == fixture {
		test.RecordChildCoverage(t)
		test.BecomeSessionLeader(t)
		require.ErrorIs(t, test.ControllingTerminalError(t), test.ErrNoDeviceOrAddress, "fresh session must have no controlling terminal")

		openPair(t)
		require.ErrorIs(t, test.ControllingTerminalError(t), test.ErrNoDeviceOrAddress, "opening the pair must leave the session without a controlling terminal")
		t.Log("session remained without a controlling terminal")
		return
	}

	ctx, command := test.Command(t, t.Name(), "-test.v", "--", fixture)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "session-leader subprocess: %s", output)
	require.Contains(t, string(output), "session remained without a controlling terminal")
}

func TestChildControllingTerminal(t *testing.T) {
	const fixture = "pty-child"
	if os.Args[len(os.Args)-1] == fixture {
		runTerminalChild(t)
		return
	}

	master, slave := openPair(t)
	ctx, command := test.Command(t, t.Name(), "--", fixture)
	test.AttachTerminal(command, slave)
	var diagnostics bytes.Buffer
	command.Stderr = &diagnostics
	require.NoError(t, command.Start())
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})
	require.NoError(t, slave.Close())

	_, err := master.WriteString("request\n")
	require.NoError(t, err)
	err = command.Wait()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", diagnostics.String())

	// The terminal may also echo the request. Read through it to the child's response.
	output := bufio.NewScanner(master)
	for output.Scan() {
		if output.Text() == "reply: request" {
			return
		}
	}
	require.FailNowf(t, "child reply missing", "terminal read error: %v", output.Err())
}

func runTerminalChild(t *testing.T) {
	t.Helper()
	test.RecordChildCoverage(t)
	require.Equal(t, os.Getpid(), test.TerminalSession(t, os.Stdin))

	request, err := bufio.NewReader(os.Stdin).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "request\n", request)
	_, err = os.Stdout.WriteString("reply: " + request)
	require.NoError(t, err)
}

func TestPairDescriptorOwnership(t *testing.T) {
	master, slave := openPair(t)
	masterFD := test.FileDescriptor(t, master)
	slaveFD := test.FileDescriptor(t, slave)
	require.NotEqual(t, masterFD, slaveFD)

	test.CloseOnExec(t, masterFD)
	test.CloseOnExec(t, slaveFD)
	require.False(t, test.DescriptorNonblocking(t, masterFD), "master must use blocking I/O")
	require.False(t, test.DescriptorNonblocking(t, slaveFD), "slave must use blocking I/O")

	require.NoError(t, slave.Close())
	require.ErrorIs(t, test.DescriptorError(slaveFD), test.ErrBadDescriptor)
	require.NoError(t, test.DescriptorError(masterFD), "closing the slave must leave the master open")

	require.NoError(t, master.Close())
	require.ErrorIs(t, test.DescriptorError(masterFD), test.ErrBadDescriptor)
}

func TestOpenDescriptorExhaustion(t *testing.T) {
	const fixture = "pty-limit"
	if os.Args[len(os.Args)-1] == fixture {
		checkOpenDescriptorExhaustion(t)
		return
	}

	ctx, command := test.Command(t, t.Name(), "-test.v", "--", fixture)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "descriptor-limit subprocess: %s", output)
	require.Contains(t, string(output), "verified both acquisition failures")
}

func checkOpenDescriptorExhaustion(t *testing.T) {
	t.Helper()
	test.RecordChildCoverage(t)
	release := test.ExhaustDescriptors(t)

	master, slave, err := pty.Open()
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)
	require.Nil(t, master)
	require.Nil(t, slave)

	master, slave, err = pty.OpenWithSize(pty.Size{Rows: 24, Columns: 80})
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)
	require.Nil(t, master)
	require.Nil(t, slave)

	slot := release()
	master, slave, err = pty.Open()
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)
	require.Nil(t, master)
	require.Nil(t, slave)
	require.Equal(t, slot, test.DescriptorSlot(t), "failed slave acquisition must release the master")

	t.Log("verified both acquisition failures")
}

func openPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()

	master, slave, err := pty.Open()
	require.NoError(t, err)
	test.Cleanup(t, master)
	test.Cleanup(t, slave)
	return master, slave
}
