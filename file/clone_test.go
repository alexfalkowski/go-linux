//go:build linux

package file_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestCloneRejectsUnavailableHandles(t *testing.T) {
	live := test.TempFile(t, 0)
	closed := test.TempFile(t, 0)
	require.NoError(t, closed.Close())

	for _, scenario := range []struct {
		name string
		file *os.File
		want error
	}{
		{name: "nil", want: os.ErrInvalid},
		{name: "zero", file: new(os.File), want: os.ErrInvalid},
		{name: "closed", file: closed, want: os.ErrClosed},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.ErrorIs(t, file.Clone(scenario.file, live), scenario.want)
			require.ErrorIs(t, file.Clone(live, scenario.file), scenario.want)
		})
	}
}

func TestClonePreservesKernelErrorAndBorrowedFiles(t *testing.T) {
	source := test.TempFile(t, 0)
	test.WriteAt(t, source, 0, "original")
	path := filepath.Join(filepath.Dir(source.Name()), "destination")
	require.NoError(t, os.WriteFile(path, []byte("existing"), 0o600))
	destination := test.OpenFile(t, path)

	err := file.Clone(source, destination)
	require.ErrorIs(t, err, test.ErrBadDescriptor)
	var linkError *os.LinkError
	require.ErrorAs(t, err, &linkError)
	require.Equal(t, "ficlone", linkError.Op)
	require.Equal(t, source.Name(), linkError.Old)
	require.Equal(t, destination.Name(), linkError.New)
	require.Equal(t, "original", string(test.ReadAt(t, source, 0, len("original"))))
	require.Equal(t, "existing", string(test.ReadAt(t, destination, 0, len("existing"))))
}
