//go:build linux

package quota_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/quota"
	"github.com/stretchr/testify/require"
)

func TestProjectUsageRejectsInvalidAndClosedFiles(t *testing.T) {
	usage, err := quota.ProjectUsage(nil, 100)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, usage)

	usage, err = quota.ProjectUsage(&os.File{}, 100)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, usage)

	f := test.OpenFile(t, t.TempDir())
	require.NoError(t, f.Close())

	usage, err = quota.ProjectUsage(f, 100)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, usage)
}

func TestProjectUsageTracksOpenUnlinkedFileOnExt4(t *testing.T) {
	root := test.Ext4Filesystem(t, test.Ext4ProjectQuota)
	if root == "" {
		return
	}

	const activeID, idleID uint32 = 3_000_000_100, 101
	active := createProjectDirectory(t, root, "active", activeID)
	createProjectDirectory(t, root, "idle", idleID)
	mount := test.OpenFile(t, root)
	activeBaseline := projectUsage(t, mount, activeID)
	idleBaseline := projectUsage(t, mount, idleID)

	path := filepath.Join(active, "data")
	data, err := os.Create(path)
	require.NoError(t, err)
	test.Cleanup(t, data)
	const size = 128 << 10
	written, err := data.Write(make([]byte, size))
	require.NoError(t, err)
	require.Equal(t, size, written)
	require.NoError(t, data.Sync())
	blocks := test.FileAllocatedBlocks(t, data)
	require.Positive(t, blocks)

	charged := projectUsage(t, mount, activeID)
	require.EqualValues(t, blocks*512, charged.UsedBytes-activeBaseline.UsedBytes, "allocated space is charged in bytes")
	require.Equal(t, activeBaseline.UsedInodes+1, charged.UsedInodes, "the new inode is charged to the active project")
	idleUsage := projectUsage(t, data, idleID)
	require.Equal(t, idleBaseline, idleUsage, "the file identifies the filesystem, and the ID selects the account")
	offset, err := data.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.Equal(t, int64(size), offset, "the borrowed file keeps its offset")

	require.NoError(t, os.Remove(path))
	entries, err := os.ReadDir(active)
	require.NoError(t, err)
	require.Empty(t, entries, "a directory walk can no longer see the data")
	usage := projectUsage(t, mount, activeID)
	require.Equal(t, charged, usage, "an open unlinked file is still charged")
	reportedBytes, reportedInodes := test.ReportProjectQuota(t, mount, activeID)
	require.Equal(t, quota.Usage{UsedBytes: reportedBytes, UsedInodes: reportedInodes}, usage, "independent kernel quota report")

	require.NoError(t, data.Close())
	usage = projectUsage(t, mount, activeID)
	require.Equal(t, activeBaseline, usage, "closing the last handle releases the charge")
}

func TestProjectUsagePreservesDisabledAccountingError(t *testing.T) {
	root := test.Ext4Filesystem(t, test.Ext4NoQuota)
	if root == "" {
		return
	}

	mount := test.OpenFile(t, root)
	usage, err := quota.ProjectUsage(mount, 100)
	require.ErrorIs(t, err, test.ErrNoProcess)
	require.Zero(t, usage)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, root, pathError.Path)
	_, err = mount.Stat()
	require.NoError(t, err, "the caller can still use the borrowed directory")
}

func createProjectDirectory(t *testing.T, root, name string, id uint32) string {
	t.Helper()
	path := filepath.Join(root, name)
	require.NoError(t, os.Mkdir(path, 0o700))
	dir := test.OpenFile(t, path)
	test.SetDirectoryProject(t, dir, id)
	return path
}

func projectUsage(t *testing.T, f *os.File, id uint32) quota.Usage {
	t.Helper()
	usage, err := quota.ProjectUsage(f, id)
	require.NoError(t, err)
	return usage
}
