//go:build linux

package pty_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/pty"
	"github.com/stretchr/testify/require"
)

func TestOpenWithSizeSetsTheSlaveWindow(t *testing.T) {
	size := pty.Size{Rows: 27, Columns: 92, WidthPixels: 736, HeightPixels: 432}
	master, slave, err := pty.OpenWithSize(size)
	require.NoError(t, err)
	test.Cleanup(t, master)
	test.Cleanup(t, slave)

	require.Equal(t, size, test.TerminalSize(t, slave))
	require.Equal(t, size, test.TerminalSize(t, master))
}

func TestSetSize(t *testing.T) {
	master, slave := openPair(t)

	size := pty.Size{Rows: 31, Columns: 87, WidthPixels: 694, HeightPixels: 492}
	require.NoError(t, pty.SetSize(master, size))
	require.Equal(t, size, test.TerminalSize(t, slave))
	require.NoError(t, pty.SetSize(slave, pty.Size{}))
	require.Equal(t, pty.Size{}, test.TerminalSize(t, master))
}

func TestSetSizeInvalidTerminal(t *testing.T) {
	require.ErrorIs(t, pty.SetSize(nil, pty.Size{}), os.ErrInvalid)
	var zero os.File
	require.ErrorIs(t, pty.SetSize(&zero, pty.Size{}), os.ErrInvalid)

	file := test.TempFile(t, 0)
	fd := test.FileDescriptor(t, file)
	require.ErrorIs(t, pty.SetSize(file, pty.Size{}), test.ErrNotTerminal)
	require.NoError(t, test.DescriptorError(fd), "failed SetSize must leave the borrowed file open")

	master, _ := openPair(t)
	require.NoError(t, master.Close())
	require.ErrorIs(t, pty.SetSize(master, pty.Size{}), os.ErrClosed)
}
