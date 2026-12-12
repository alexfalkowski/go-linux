//go:build linux

package file_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestVerityRejectsUnavailableFiles(t *testing.T) {
	require.ErrorIs(t, file.EnableVerity(nil), os.ErrInvalid)
	digest, err := file.MeasureVerity(nil)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, digest)

	var zero os.File
	require.ErrorIs(t, file.EnableVerity(&zero), os.ErrInvalid)
	digest, err = file.MeasureVerity(&zero)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, digest)

	f := test.TempFile(t, 0)
	require.NoError(t, f.Close())
	err = file.EnableVerity(f)
	require.ErrorIs(t, err, os.ErrClosed)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "enable-verity", pathError.Op)
	require.Equal(t, f.Name(), pathError.Path)

	digest, err = file.MeasureVerity(f)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, digest)
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "measure-verity", pathError.Op)
	require.Equal(t, f.Name(), pathError.Path)
}
