//go:build linux

package file_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestRotateLogReplaysCompleteRecordsInFreshProcess(t *testing.T) {
	const marker = "replay-rotated-log"
	args := os.Args
	if len(args) >= 3 && args[len(args)-2] == marker {
		records, err := replayRotatedLog(args[len(args)-1])
		require.NoError(t, err)
		_, err = fmt.Fprintf(os.Stdout, "%q\n", records)
		require.NoError(t, err)
		return
	}

	directory := t.TempDir()
	require.NoError(t, writeRotatedLog(directory))
	require.NoFileExists(t, filepath.Join(directory, "0001.pending"))
	first := test.OpenFile(t, filepath.Join(directory, "0001.log"))
	second := test.OpenFile(t, filepath.Join(directory, "0002.log"))
	sealed, err := first.Stat()
	require.NoError(t, err)
	require.EqualValues(t, len("first\nsecond\n"), sealed.Size(), "reserved space must stay outside the sealed log")
	require.GreaterOrEqual(t, test.FileAllocatedBlocks(t, first), int64(64*1024/512), "the sealed log retains its preallocated space")
	active, err := second.Stat()
	require.NoError(t, err)
	require.EqualValues(t, len("third\nfourth\npartial"), active.Size(), "the active file keeps the partial tail at its logical end")

	ctx, child := test.Command(t, t.Name(), "--", marker, directory)
	output, err := child.CombinedOutput()
	require.NoError(t, ctx.Err())
	require.NoError(t, err, "%s", output)
	replayed, _, _ := strings.Cut(string(output), "\n")
	require.Equal(t, "[\"first\" \"second\" \"third\" \"fourth\"]", replayed)
}

func TestIsNilOrZeroRecognizesOnlyUninitializedFiles(t *testing.T) {
	require.True(t, file.IsNilOrZero(nil), "nil pointer")
	require.True(t, file.IsNilOrZero(new(os.File)), "zero value")

	f := test.TempFile(t, 0)
	require.False(t, file.IsNilOrZero(f), "open file")
	require.NoError(t, f.Close())
	require.False(t, file.IsNilOrZero(f), "closed file")
}

func TestUnavailableAnchorsRejectEveryOperation(t *testing.T) {
	closed := test.OpenFile(t, t.TempDir())
	require.NoError(t, closed.Close())

	live := test.OpenFile(t, t.TempDir())
	for _, scenario := range []struct {
		wantErr error
		dir     *os.File
		name    string
	}{
		{name: "nil", wantErr: os.ErrInvalid},
		{name: "closed", dir: closed, wantErr: os.ErrClosed},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			opened, err := file.OpenAt(scenario.dir, ".", file.OpenOptions{})
			require.ErrorIs(t, err, scenario.wantErr)
			require.Nil(t, opened)

			metadata, err := file.Stat(scenario.dir, file.MaskBasic)
			require.ErrorIs(t, err, scenario.wantErr)
			require.Zero(t, metadata)

			require.ErrorIs(t, file.RenameAt(scenario.dir, "a", live, "b", file.Replace), scenario.wantErr)
			require.ErrorIs(t, file.RenameAt(live, "a", scenario.dir, "b", file.Replace), scenario.wantErr)
		})
	}
}

func TestRegularFilesCannotAnchorChildOperations(t *testing.T) {
	live := test.OpenFile(t, t.TempDir())
	regular := test.TempFile(t, 0)
	opened, err := file.OpenAt(regular, "child", file.OpenOptions{})
	require.ErrorIs(t, err, test.ErrNotDirectory)
	require.Nil(t, opened)

	_, err = file.StatAt(regular, "child", file.StatOptions{})
	require.ErrorIs(t, err, test.ErrNotDirectory)

	require.ErrorIs(t, file.RenameAt(live, ".", regular, "child", file.Replace), test.ErrNotDirectory)
}

func TestOpenedDescriptorsAreCloseOnExec(t *testing.T) {
	dir := test.OpenFile(t, t.TempDir())
	before := test.Descriptors(t)
	opened, err := file.OpenAt(dir, ".", file.OpenOptions{Flags: file.Path | file.Directory})
	require.NoError(t, err)
	test.Cleanup(t, opened)
	test.CloseOnExec(t, test.NewDescriptor(t, before))
	require.NoError(t, opened.Close())
}

func TestSuccessfulAndFailedOpensReleaseDescriptors(t *testing.T) {
	dir := test.OpenFile(t, t.TempDir())
	before := test.Descriptors(t)

	for range 25 {
		opened, err := file.OpenAt(dir, ".", file.OpenOptions{})
		require.NoError(t, err)

		require.NoError(t, opened.Close())

		opened, err = file.OpenAt(dir, "absent", file.OpenOptions{Resolve: file.Beneath})
		require.ErrorIs(t, err, test.ErrNotExist)
		require.Nil(t, opened)
	}

	require.Equal(t, before, test.Descriptors(t), "successful and failed opens must release every descriptor")
}

func TestConcurrentAnchorCloseCannotLeakOrRetargetOperations(t *testing.T) {
	before := test.Descriptors(t)
	root := t.TempDir()
	for range 30 {
		dir := test.OpenFile(t, root)
		start := make(chan struct{})
		results := make(chan error, 2)
		rename := make(chan error, 1)
		go func() {
			<-start
			opened, err := file.OpenAt(dir, ".", file.OpenOptions{Flags: file.Path})
			if err != nil {
				results <- err
				return
			} else {
				results <- opened.Close()
			}
		}()

		go func() {
			<-start
			_, err := file.Stat(dir, file.MaskBasic)
			results <- err
		}()

		go func() {
			<-start
			rename <- file.RenameAt(dir, "absent", dir, "other", file.NoReplace)
		}()

		close(start)
		require.NoError(t, dir.Close())

		for range 2 {
			err := test.Receive(t, results)
			if !errors.Is(err, os.ErrClosed) {
				require.NoError(t, err)
			}
		}

		if err := test.Receive(t, rename); !errors.Is(err, os.ErrClosed) {
			require.ErrorIs(t, err, test.ErrNotExist)
		}
	}

	require.Equal(t, before, test.Descriptors(t))
}

func TestOpenAtExhaustionLeavesBorrowedAnchorUsable(t *testing.T) {
	if os.Args[len(os.Args)-1] != "file-limit" {
		ctx, command := test.Command(t, "TestOpenAtExhaustionLeavesBorrowedAnchorUsable", "-test.v", "--", "file-limit")
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err())
		require.NoError(t, err, "descriptor-limit subprocess: %s", output)
		require.Contains(t, string(output), "verified open exhaustion")
		return
	}

	dir := test.OpenFile(t, t.TempDir())
	freeSlot := test.ExhaustDescriptors(t)
	opened, err := file.OpenAt(dir, ".", file.OpenOptions{})
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)
	require.Nil(t, opened)

	_, err = file.Stat(dir, file.MaskBasic)
	require.NoError(t, err, "failed open must not consume its borrowed directory")

	freeSlot()
	opened, err = file.OpenAt(dir, ".", file.OpenOptions{})
	require.NoError(t, err)

	require.NoError(t, opened.Close())

	t.Log("verified open exhaustion")
}
