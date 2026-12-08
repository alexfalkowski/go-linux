//go:build linux

package cgroup_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestStartPlacesFirstChildActionInGroup(t *testing.T) {
	group, path := test.DelegatedCgroupWithPath(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-c", `
		while IFS= read -r membership <&3; do
			case "$membership" in
				0::*/"$WORKLOAD_NAME") printf 'R'; read -r release; exit ;;
			esac
		done 3< /proc/self/cgroup
		exit 1
	`)
	command.Env = append(command.Environ(), "WORKLOAD_NAME="+filepath.Base(path))
	input, err := command.StdinPipe()
	require.NoError(t, err)
	reader, writer := test.Pipe(t)
	command.Stdout = writer
	test.CleanupCommand(t, command)

	require.NoError(t, group.Start(command))
	require.NoError(t, writer.Close())
	require.NoError(t, reader.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.Equal(t, byte('R'), test.ChildMarker(t, reader))
	require.Equal(t, []int{command.Process.Pid}, test.Value(t, group.Processes))
	require.Equal(t, uint64(1), test.Value(t, group.PIDsCurrent))

	_, err = io.WriteString(input, "exit\n")
	require.NoError(t, err)
	require.NoError(t, command.Wait())
}

func TestStartHonorsTaskAdmission(t *testing.T) {
	group := test.DelegatedCgroup(t)
	require.NoError(t, group.SetPIDsMax(0))
	command := exec.CommandContext(t.Context(), "/bin/true")
	test.CleanupCommand(t, command)

	require.ErrorIs(t, group.Start(command), test.ErrTryAgain)
	require.Nil(t, command.Process)
}

func TestStartPreservesCredentialsAndAttributes(t *testing.T) {
	group := test.DelegatedCgroup(t)
	command := exec.CommandContext(t.Context(), "/bin/sh", "-c", "id -u; id -g")
	uid, gid := test.SetCgroupChildCredentials(command)
	original := command.SysProcAttr
	reader, writer := test.Pipe(t)
	command.Stdout = writer
	test.CleanupCommand(t, command)

	require.NoError(t, group.Start(command))
	require.NoError(t, writer.Close())
	require.NoError(t, command.Wait())

	output, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, strconv.Itoa(uid)+"\n"+strconv.Itoa(gid)+"\n", string(output))
	require.Same(t, original, command.SysProcAttr)
	require.False(t, original.UseCgroupFD)
}

func TestStartPlacesPIDNamespaceInitInGroup(t *testing.T) {
	group := test.DelegatedCgroup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-c", `printf '%s\n' "$$"`)
	command.SysProcAttr = test.MappedPIDNamespace()
	var output strings.Builder
	command.Stdout = &output
	test.CleanupCommand(t, command)

	require.NoError(t, group.Start(command))
	require.NoError(t, command.Wait())

	require.Equal(t, "1\n", output.String(), "the child must be init in its PID namespace")
	require.Equal(t, uint64(1), test.Value(t, group.PIDsPeak), "the command must charge the delegated group")
}

func TestStartFailureClosesCommandPipes(t *testing.T) {
	group := test.DelegatedCgroup(t)
	command := exec.CommandContext(t.Context(), "/bin/true")
	command.Path = filepath.Join(t.TempDir(), "missing")
	input, err := command.StdinPipe()
	require.NoError(t, err)
	reader, writer := test.Pipe(t)
	command.Stderr = writer
	test.CleanupCommand(t, command)

	require.ErrorIs(t, group.Start(command), os.ErrNotExist)
	require.Nil(t, command.Process)
	_, err = io.WriteString(input, "unused\n")
	require.ErrorIs(t, err, os.ErrClosed)

	_, err = io.WriteString(writer, "caller owned\n")
	require.NoError(t, err)
	require.NoError(t, reader.SetReadDeadline(time.Now().Add(5*time.Second)))
	line := make([]byte, len("caller owned\n"))
	_, err = io.ReadFull(reader, line)
	require.NoError(t, err)
	require.Equal(t, "caller owned\n", string(line))
}

func TestStartRejectsRemovedGroup(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	group := test.CgroupChild(t, parent, "removed")
	require.NoError(t, parent.Remove("removed"))
	command := exec.CommandContext(t.Context(), "/bin/true")
	test.CleanupCommand(t, command)

	require.ErrorIs(t, group.Start(command), os.ErrNotExist)
	require.Nil(t, command.Process)
}

func TestStartRejectsUnwritableGroup(t *testing.T) {
	group, path := test.DelegatedCgroupWithPath(t)
	test.MakeCgroupControlReadOnly(t, filepath.Join(path, "cgroup.procs"))
	command := exec.CommandContext(t.Context(), "/bin/true")
	test.CleanupCommand(t, command)

	require.ErrorIs(t, group.Start(command), test.ErrPermissionDenied)
	require.Nil(t, command.Process)
}

func TestStartRejectsCommandReuse(t *testing.T) {
	group := test.DelegatedCgroup(t)
	command := exec.CommandContext(t.Context(), "/bin/true")
	test.CleanupCommand(t, command)
	require.NoError(t, group.Start(command))
	require.NoError(t, command.Wait())

	require.ErrorContains(t, group.Start(command), "already started")
}

func TestStartRejectsExistingPlacement(t *testing.T) {
	group := test.CurrentCgroup(t)
	require.NoError(t, group.Close())
	command := exec.CommandContext(t.Context(), "/bin/true")
	test.SetCgroupTargetRequest(command)

	require.ErrorIs(t, group.Start(command), os.ErrInvalid)
	require.Nil(t, command.Process)
}

func TestStartRejectsNilCommand(t *testing.T) {
	var group cgroup.Group

	require.ErrorIs(t, group.Start(nil), os.ErrInvalid)
}

func TestStartOnClosedGroupLeavesCommandAvailable(t *testing.T) {
	group := test.CurrentCgroup(t)
	require.NoError(t, group.Close())
	command := exec.CommandContext(t.Context(), "/bin/true")

	require.ErrorIs(t, group.Start(command), os.ErrClosed)
	require.NoError(t, command.Run())
}

func TestStartKeepsGroupDuringConcurrentClose(t *testing.T) {
	observer := test.DelegatedCgroupProcess(t)
	if observer == nil {
		return
	}

	before := test.Descriptors(t)
	group := test.InheritedCgroup(t)
	command := exec.CommandContext(t.Context(), "/bin/true")
	test.CleanupCommand(t, command)

	resume := test.PauseAtClone3(t, func() error {
		return group.Start(command)
	})
	closed := make(chan error, 1)
	go func() {
		closed <- group.Close()
	}()

	require.Eventually(t, func() bool {
		_, err := group.Processes()
		return errors.Is(err, os.ErrClosed)
	}, 5*time.Second, time.Millisecond, "Close must have reached the starting handle before clone continues")

	require.NoError(t, resume())
	require.NoError(t, test.Receive(t, closed))
	require.NoError(t, command.Wait())
	require.Equal(t, uint64(1), test.Value(t, observer.PIDsPeak), "the original group must account for the child")
	require.Equal(t, before, test.Descriptors(t))
}
