//go:build linux

package uring_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestSyncCompletesWithNoByteCount(t *testing.T) {
	cases := []struct {
		name string
		mode uring.SyncMode
	}{
		{name: "data and metadata", mode: uring.SyncAll},
		{name: "data", mode: uring.SyncData},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
			f := test.TempFile(t, 0)
			_, err := f.WriteString("data")
			require.NoError(t, err)

			id, err := queue.SubmitSync(f, tc.mode)
			require.NoError(t, err)
			require.NotZero(t, id)
			require.NoError(t, f.Close())

			result, err := queue.Wait()
			require.NoError(t, err)
			require.Equal(t, uring.Completion{ID: id}, result)
		})
	}
}

func TestSyncReportsKernelErrorForPathOnlyFile(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	f := test.TempFile(t, 0)
	dir := test.OpenFile(t, filepath.Dir(f.Name()))
	path, err := file.OpenAt(dir, filepath.Base(f.Name()), file.OpenOptions{Flags: file.Path})
	require.NoError(t, err)
	test.Cleanup(t, path)

	id, err := queue.SubmitSync(path, uring.SyncAll)
	require.NoError(t, err)

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, id, result.ID)
	require.Zero(t, result.N)
	require.ErrorIs(t, result.Err, test.ErrBadDescriptor)
}

func TestSyncRejectsUnknownModeWithoutFillingQueue(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	f := test.TempFile(t, 0)

	id, err := queue.SubmitSync(f, uring.SyncMode(2))
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, id)

	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}
