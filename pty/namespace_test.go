//go:build linux

package pty_test

import (
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/pty"
	"github.com/stretchr/testify/require"
)

func TestOpenWithHiddenPeerPath(t *testing.T) {
	if !test.MountNamespace(t) {
		return
	}
	directory := test.HidePTYPaths(t)

	master, slave, err := pty.Open()
	require.NoError(t, err)
	test.Cleanup(t, master)
	test.Cleanup(t, slave)
	require.NoError(t, directory.Close())

	number, err := test.TerminalNumber(t, master)
	require.NoError(t, err)
	path := fmt.Sprintf("/dev/pts/%d", number)
	peer, err := os.OpenFile(path, os.O_RDWR, 0)
	if err == nil {
		test.Cleanup(t, peer)
	}
	require.ErrorIs(t, err, os.ErrNotExist, "opening the matching slave at %s", path)

	const message = "hidden peer"
	written, err := io.WriteString(slave, message)
	require.NoError(t, err)
	require.Equal(t, len(message), written)

	received := make([]byte, len(message))
	_, err = io.ReadFull(master, received)
	require.NoError(t, err)
	require.Equal(t, message, string(received))
}
