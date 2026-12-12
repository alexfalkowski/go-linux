//go:build linux

package mount_test

import (
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/file"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestEnableVerityProtectsFileAndPersistsDigest(t *testing.T) {
	root := test.Ext4Filesystem(t, test.Ext4Verity)
	if root == "" {
		return
	}

	const content = "verified artifact\n"
	// Generated with fsverity digest --hash-alg=sha256 --block-size=4096.
	const expected = "fb74295670d74fb1a94e558ce89dc14b98749bec6053a05197d52c0ca339ff09"
	path := filepath.Join(root, "artifact")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	reader := test.OpenFile(t, path)
	digest, err := file.MeasureVerity(reader)
	require.ErrorIs(t, err, test.ErrNoData)
	require.Zero(t, digest)

	writer := test.OpenWritableFile(t, path)
	require.ErrorIs(t, file.EnableVerity(reader), test.ErrTextFileBusy)
	require.NoError(t, writer.Close())

	_, err = reader.Seek(1, io.SeekStart)
	require.NoError(t, err)
	require.NoError(t, file.EnableVerity(reader))
	position, err := reader.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.Equal(t, int64(1), position)
	require.ErrorIs(t, file.EnableVerity(reader), test.ErrExists)
	require.NoError(t, reader.Close())

	reader = test.OpenFile(t, path)
	_, err = reader.Seek(1, io.SeekStart)
	require.NoError(t, err)
	digest, err = file.MeasureVerity(reader)
	require.NoError(t, err)
	require.Equal(t, file.VeritySHA256, digest.Algorithm)
	require.Equal(t, expected, hex.EncodeToString(digest.Bytes))
	position, err = reader.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.Equal(t, int64(1), position)

	require.ErrorIs(t, os.Truncate(path, 0), test.ErrOperationNotPermitted)
	data := make([]byte, len(content))
	_, err = reader.ReadAt(data, 0)
	require.NoError(t, err)
	require.Equal(t, content, string(data))
}

func TestMeasureVerityReadsSHA512Digest(t *testing.T) {
	root := test.Ext4Filesystem(t, test.Ext4Verity)
	if root == "" {
		return
	}

	// Generated with fsverity digest --hash-alg=sha512 --block-size=4096.
	const expected = "efe00d260972a0e6d8239cc371938e2d43ce2e5da2eff24fbe91289648f077443491b30c73d8b1ae026b5a10594da491cd90e19063b60ce82632d326d1905877"
	path := filepath.Join(root, "artifact")
	require.NoError(t, os.WriteFile(path, []byte("verified artifact\n"), 0o600))
	reader := test.OpenFile(t, path)
	test.EnableSHA512Verity(t, reader)

	digest, err := file.MeasureVerity(reader)
	require.NoError(t, err)
	require.Equal(t, file.VeritySHA512, digest.Algorithm)
	require.Equal(t, expected, hex.EncodeToString(digest.Bytes))
}

func TestVerityPreservesUnsupportedFilesystemErrors(t *testing.T) {
	root := test.Ext4Filesystem(t, test.Ext4NoQuota)
	if root == "" {
		return
	}

	path := filepath.Join(root, "artifact")
	require.NoError(t, os.WriteFile(path, []byte("unprotected artifact\n"), 0o600))
	reader := test.OpenFile(t, path)
	require.ErrorIs(t, file.EnableVerity(reader), test.ErrNotSupported)
	digest, err := file.MeasureVerity(reader)
	require.ErrorIs(t, err, test.ErrNotSupported)
	require.Zero(t, digest)
}
