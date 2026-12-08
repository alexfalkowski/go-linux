//go:build linux

package uring_test

import (
	"io"
	"os"
	"runtime"
	"testing"
	"weak"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestReadvAtDistributesShortReadWithoutMovingFileOffset(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("abcdef")
	require.NoError(t, err)
	header, body := []byte("??"), []byte("????")

	id, err := queue.SubmitReadvAt(file, [][]byte{header, nil, body}, 2)
	require.NoError(t, err)

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 4}, result)
	require.Equal(t, "cd", string(header))
	require.Equal(t, "ef??", string(body))

	offset, err := file.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, 6, offset)
}

func TestWritevAtUsesRequestedOffsetOnAppendFile(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("abcde")
	require.NoError(t, err)
	appendFile, err := os.OpenFile(file.Name(), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	test.Cleanup(t, appendFile)

	id, err := queue.SubmitWritevAt(appendFile, [][]byte{[]byte("A"), nil, []byte("BC")}, 1)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 3}, result)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "aABCe", string(content))
}

func TestWritevAtRetainsFileAndBackingBuffersUntilCompletion(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	before := test.Descriptors(t)
	file := test.TempFile(t, 0)
	path := file.Name()
	// Use separate allocations larger than Go's tiny allocator can combine.
	const header = "journal record header\n"
	const payload = "journal record payload\n"
	buffers := [][]byte{[]byte(header), []byte(payload)}
	headerRef := weak.Make(&buffers[0][0])
	payloadRef := weak.Make(&buffers[1][0])

	id, err := queue.SubmitWritevAt(file, buffers, 0)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	clear(buffers)
	runtime.GC()
	require.NotNil(t, headerRef.Value())
	require.NotNil(t, payloadRef.Value())

	held := test.NewDescriptor(t, before)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: len(header) + len(payload)}, result)
	require.NotContains(t, test.Descriptors(t), held)

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, header+payload, string(content))
}

func TestReadvAtRejectsInvalidVectors(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	large := make([]byte, 2<<20)
	oversized := make([][]byte, 1024)
	for i := range oversized {
		oversized[i] = large
	}
	overLimit := make([][]byte, 1025)
	overLimit[0] = make([]byte, 1)
	cases := []struct {
		name    string
		buffers [][]byte
	}{
		{name: "empty list"},
		{name: "empty elements", buffers: [][]byte{nil, {}}},
		{name: "too many buffers", buffers: overLimit},
		{name: "aggregate exceeds signed byte count", buffers: oversized},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := queue.SubmitReadvAt(file, tc.buffers, 0)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Zero(t, id)

			_, err = queue.Wait()
			require.ErrorIs(t, err, uring.ErrNoPending)
		})
	}
}

func TestRefusedWritevAtReleasesFileReference(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	before := test.Descriptors(t)

	test.LockedThread(t, func() {
		test.RefuseIOUringEnter(t)
		id, err := queue.SubmitWritevAt(file, [][]byte{[]byte("header"), []byte("payload")}, 0)
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Zero(t, id)
	})

	require.Equal(t, before, test.Descriptors(t))
	_, err := queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}
