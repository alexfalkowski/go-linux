//go:build linux

package test

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// HidePTYPaths hides a private devpts mount behind a new /dev. Call it only
// in a MountNamespace child. Close the returned directory after opening the
// pair to remove the fixture's path to the hidden mount.
func HidePTYPaths(t *testing.T) *os.File {
	t.Helper()

	require.NoError(t, unix.Mount("devpts", "/dev/pts", "devpts", unix.MS_NOSUID|unix.MS_NOEXEC, "mode=0600,ptmxmode=0666"))
	t.Cleanup(func() {
		require.NoError(t, unix.Unmount("/dev/pts", 0))
	})
	directory := OpenFile(t, "/dev/pts")

	require.NoError(t, unix.Mount("tmpfs", "/dev", "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=0755"))
	t.Cleanup(func() {
		require.NoError(t, unix.Unmount("/dev", 0))
	})
	require.NoError(t, os.Mkdir("/dev/pts", 0o755))

	// Resolving ptmx through the directory descriptor preserves the devpts
	// mount in the master's kernel path without exposing a /dev/pts entry.
	target := fmt.Sprintf("/proc/self/fd/%d/ptmx", directory.Fd())
	require.NoError(t, os.Symlink(target, "/dev/ptmx"))
	return directory
}
