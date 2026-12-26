//go:build linux

package seccomp_test

import (
	"io"
	"math"
	"os"
	"os/exec"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/stretchr/testify/require"
)

func TestAddFileReplacesAnOccupiedDescriptorBeforeSeparateReply(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationFileTarget(t)
	source := test.NotificationFileSource(t, "abc")
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	descriptor, err := listener.AddFile(request.ID, source, seccomp.FileOptions{
		Placement: seccomp.ReplaceDescriptor, TargetDescriptor: 0, Flags: seccomp.InheritOnExec,
	})
	require.NoError(t, err)
	require.Zero(t, descriptor, "the target's stdin was occupied by the fixture pipe")
	require.NoError(t, source.Close(), "the caller still owns the source")
	require.NoError(t, listener.ValidateID(request.ID), "injection alone leaves the reply pending")

	require.ErrorIs(t, listener.Respond(request.ID, -1), os.ErrInvalid)
	require.NoError(t, listener.Respond(request.ID, int64(descriptor)))

	result := target.Result(t)
	require.EqualValues(t, descriptor, result.Value)
	require.Equal(t, "abc", result.FileContent)
	require.False(t, result.CloseOnExec, "InheritOnExec clears the target descriptor flag")
}

func TestAddFileAndRespondReturnsAFileWithSharedOffset(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationFileTarget(t)
	source := test.NotificationFileSource(t, "skipabc")
	_, err := source.Seek(4, io.SeekStart)
	require.NoError(t, err)
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	descriptor, err := listener.AddFileAndRespond(request.ID, source, seccomp.FileOptions{})
	require.NoError(t, err)

	result := target.Result(t)
	require.EqualValues(t, descriptor, result.Value)
	require.GreaterOrEqual(t, result.Value, int64(3), "default placement preserves the target's standard descriptors")
	require.Equal(t, "abc", result.FileContent)
	require.True(t, result.CloseOnExec, "the default closes the target descriptor on exec")
	offset, err := source.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, 7, offset, "target reads advance the caller's still-open file")
	require.ErrorIs(t, listener.Respond(request.ID, 0), test.ErrNotExist)
}

func TestRejectedAtomicInstallationLeavesNotificationPending(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationFileTarget(t)
	source := test.NotificationFileSource(t, "abc")
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)
	before := test.Descriptors(t)

	descriptor, err := listener.AddFileAndRespond(request.ID, source, seccomp.FileOptions{
		Placement: seccomp.ReplaceDescriptor, TargetDescriptor: math.MaxInt32,
	})
	require.ErrorIs(t, err, test.ErrBadDescriptor, "the slot is beyond the target's descriptor limit")
	require.Equal(t, -1, descriptor)
	require.Equal(t, before, test.Descriptors(t))
	require.NoError(t, listener.ValidateID(request.ID))

	descriptor, err = listener.AddFileAndRespond(request.ID, source, seccomp.FileOptions{})
	require.NoError(t, err)
	result := target.Result(t)
	require.EqualValues(t, descriptor, result.Value)
	require.Equal(t, "abc", result.FileContent)
}

func TestAddFileRejectsStaleIDWithoutConsumingSource(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationFileTarget(t)
	source := test.NotificationFileSource(t, "abc")
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)
	require.NoError(t, target.Command.Process.Kill())
	var exit *exec.ExitError
	require.ErrorAs(t, target.Command.Wait(), &exit)
	before := test.Descriptors(t)

	descriptor, err := listener.AddFile(request.ID, source, seccomp.FileOptions{})
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Equal(t, -1, descriptor)

	require.Equal(t, before, test.Descriptors(t))
	data, err := io.ReadAll(source)
	require.NoError(t, err)
	require.Equal(t, "abc", string(data))
}

func TestAddFileRejectsInvalidArgumentsWithoutAnswering(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, target := test.StartNotificationFileTarget(t)
	source := test.NotificationFileSource(t, "abc")
	closed := test.TempFile(t, 0)
	require.NoError(t, closed.Close())
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)

	for _, scenario := range []struct {
		source  *os.File
		want    error
		name    string
		options seccomp.FileOptions
	}{
		{name: "nil source", want: os.ErrInvalid},
		{name: "zero source", source: new(os.File), want: os.ErrInvalid},
		{name: "closed source", source: closed, want: os.ErrClosed},
		{name: "unknown flags", source: source, options: seccomp.FileOptions{Flags: 2}, want: os.ErrInvalid},
		{name: "unknown placement", source: source, options: seccomp.FileOptions{Placement: 2}, want: os.ErrInvalid},
		{name: "unexpected slot", source: source, options: seccomp.FileOptions{TargetDescriptor: 1}, want: os.ErrInvalid},
		{name: "negative slot", source: source, options: seccomp.FileOptions{Placement: seccomp.ReplaceDescriptor, TargetDescriptor: -1}, want: os.ErrInvalid},
		{name: "unrepresentable slot", source: source, options: seccomp.FileOptions{Placement: seccomp.ReplaceDescriptor, TargetDescriptor: math.MaxInt}, want: os.ErrInvalid},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			descriptor, err := listener.AddFileAndRespond(request.ID, scenario.source, scenario.options)
			require.ErrorIs(t, err, scenario.want)
			require.Equal(t, -1, descriptor)
			require.NoError(t, listener.ValidateID(request.ID))
		})
	}
}

func TestAddFileRejectsClosedListener(t *testing.T) {
	if !test.NotificationProcess(t) {
		return
	}

	listener, _ := test.StartNotificationTarget(t)
	source := test.TempFile(t, 0)
	require.NoError(t, listener.Close())

	descriptor, err := listener.AddFile(0, source, seccomp.FileOptions{})
	require.ErrorIs(t, err, os.ErrClosed)
	require.Equal(t, -1, descriptor)
}

func TestRestartableListenerTransfersPathOnlyFile(t *testing.T) {
	test.RequireLinux74(t)
	if !test.NotificationProcess(t) {
		return
	}
	listener, target := test.StartRestartableFileTarget(t)
	dir := test.OpenFile(t, t.TempDir())
	source, err := file.OpenAt(dir, ".", file.OpenOptions{Flags: file.Path})
	require.NoError(t, err)
	test.Cleanup(t, source)
	target.Call(t)
	request, err := listener.Receive()
	require.NoError(t, err)
	descriptor, err := listener.AddFileAndRespond(request.ID, source, seccomp.FileOptions{})
	require.NoError(t, err)
	result := target.Result(t)
	require.EqualValues(t, descriptor, result.Value)
	require.True(t, result.PathOnly)
	require.True(t, result.CloseOnExec)
	_, err = source.Stat()
	require.NoError(t, err)
}
