//go:build linux

package file_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestWriteAtomicAtRejectsInvalidArguments(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "segment-*")
	require.NoError(t, err)
	test.Cleanup(t, f)
	var zero os.File
	data := []byte("record")

	written, err := file.WriteAtomicAt(nil, data, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, written)

	written, err = file.WriteAtomicAt(&zero, data, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, written)

	written, err = file.WriteAtomicAt(f, nil, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, written)

	written, err = file.WriteAtomicAt(f, data, -1)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, written)

	require.NoError(t, f.Close())
	written, err = file.WriteAtomicAt(f, data, 0)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, written)
}

func TestWriteAtomicAtRejectsBufferedFileWithoutWriting(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "segment-*")
	require.NoError(t, err)
	test.Cleanup(t, f)
	data := make([]byte, 4096)

	written, err := file.WriteAtomicAt(f, data, 0)
	require.ErrorIs(t, err, test.ErrNotSupported)
	require.Zero(t, written)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, f.Name(), pathError.Path)

	info, err := f.Stat()
	require.NoError(t, err)
	require.Zero(t, info.Size())
}
