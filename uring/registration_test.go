//go:build linux

package uring_test

import (
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"github.com/stretchr/testify/require"
)

func TestFixedWriteUsesRegisteredFileAfterCallerClose(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("abcd")
	require.NoError(t, err)
	appendFile, err := os.OpenFile(file.Name(), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	test.Cleanup(t, appendFile)

	require.NoError(t, queue.RegisterFiles([]*os.File{nil, appendFile}))
	require.NoError(t, queue.RegisterBuffers([][]byte{nil, []byte("XY!")}))
	require.NoError(t, appendFile.Close())
	runtime.GC()

	id, err := queue.SubmitWriteFixedAt(1, 1, 2, 1)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 2}, result)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "aXYd", string(content))
}

func TestUpdatedFilesReplaceAndClearSlots(t *testing.T) {
	queue := test.IOUringQueue(t, 2, testenv.IncludeFixedIO)
	previous := test.TempFile(t, 0)
	replacement := test.TempFile(t, 0)
	require.NoError(t, queue.RegisterFiles([]*os.File{previous, previous}))
	require.NoError(t, queue.RegisterBuffers([][]byte{{'a'}, {'b'}}))

	count, err := queue.UpdateFiles(0, []*os.File{replacement, nil})
	require.NoError(t, err)
	require.Equal(t, 2, count)

	clearedID, err := queue.SubmitWriteFixedAt(1, 1, 1, 0)
	require.NoError(t, err)
	cleared, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, clearedID, cleared.ID)
	require.ErrorIs(t, cleared.Err, test.ErrBadDescriptor)

	replacementID, err := queue.SubmitWriteFixedAt(0, 0, 1, 0)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: replacementID, N: 1}, result)

	content, err := os.ReadFile(replacement.Name())
	require.NoError(t, err)
	require.Equal(t, "a", string(content))
	content, err = os.ReadFile(previous.Name())
	require.NoError(t, err)
	require.Empty(t, content)
}

func TestPartialBufferUpdateRetainsUnchangedSlot(t *testing.T) {
	readOnly := test.Anonymous(t, 1, mmap.Options{Protection: mmap.Read})
	queue := test.IOUringQueue(t, 2, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("ab")
	require.NoError(t, err)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))

	old := make([]byte, 1)
	require.NoError(t, queue.RegisterBuffers([][]byte{nil, old}))

	newBuffer := make([]byte, 1)
	count, err := queue.UpdateBuffers(0, [][]byte{newBuffer, readOnly.Bytes()})
	require.NoError(t, err)
	require.Equal(t, 1, count)
	runtime.GC()

	for slot := range 2 {
		id, err := queue.SubmitReadFixedAt(0, slot, 1, int64(slot))
		require.NoError(t, err)
		result, err := queue.Wait()
		require.NoError(t, err)
		require.Equal(t, uring.Completion{ID: id, N: 1}, result)
	}
	require.Equal(t, "a", string(newBuffer))
	require.Equal(t, "b", string(old))
}

func TestBufferUpdatePreservesLockedMemoryLimitError(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	if !test.MemoryLockLimitProcess(t, 0) {
		return
	}

	test.RecordChildCoverage(t)
	require.NoError(t, queue.RegisterBuffers([][]byte{nil}))

	count, err := queue.UpdateBuffers(0, [][]byte{{1}})
	require.ErrorIs(t, err, test.ErrNoMemory)
	require.Zero(t, count)
}

func TestFixedTablesStayInstalledUntilTerminalCompletion(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 1)
	buffer := make([]byte, 1)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{buffer}))

	id, err := queue.SubmitReadFixedAt(0, 0, 1, 0)
	require.NoError(t, err)
	require.ErrorIs(t, queue.UnregisterFiles(), test.ErrBusy)
	require.ErrorIs(t, queue.UnregisterBuffers(), test.ErrBusy)
	_, err = queue.UpdateFiles(0, []*os.File{nil})
	require.ErrorIs(t, err, test.ErrBusy)
	_, err = queue.UpdateBuffers(0, [][]byte{nil})
	require.ErrorIs(t, err, test.ErrBusy)

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 1}, result)
	require.NoError(t, queue.UnregisterFiles())
	require.NoError(t, queue.UnregisterBuffers())
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{buffer}))
}

func TestFixedRegistrationDoesNotLeakStagedDescriptorsOnFailure(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	closed := test.TempFile(t, 0)
	require.NoError(t, closed.Close())
	before := test.Descriptors(t)

	require.ErrorIs(t, queue.RegisterFiles([]*os.File{file, closed}), os.ErrClosed)
	require.Equal(t, before, test.Descriptors(t))
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.Equal(t, before, test.Descriptors(t))
}

func TestFixedRegistrationRejectsDuplicateTables(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{{1}}))

	require.ErrorIs(t, queue.RegisterFiles([]*os.File{file}), test.ErrBusy)
	require.ErrorIs(t, queue.RegisterBuffers([][]byte{{2}}), test.ErrBusy)
}

func TestFixedSubmissionRejectsInvalidTransfer(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 1)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{{0}, nil}))

	for _, tc := range []struct {
		name                string
		file, buffer, bytes int
		offset              int64
	}{
		{name: "invalid file", file: 1, bytes: 1},
		{name: "invalid buffer", buffer: -1, bytes: 1},
		{name: "empty buffer slot", buffer: 1, bytes: 1},
		{name: "empty transfer"},
		{name: "oversized transfer", bytes: 2},
		{name: "negative file offset", bytes: 1, offset: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := queue.SubmitReadFixedAt(tc.file, tc.buffer, tc.bytes, tc.offset)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Zero(t, id)
		})
	}
}

func TestDeniedFixedRegistrationLeavesTableAvailable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.IncludeFixedIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	buffer := []byte{1}

	test.LockedThread(t, func() {
		test.RefuseIOUringRegister(t)
		require.ErrorIs(t, queue.RegisterBuffers([][]byte{buffer}), test.ErrPermissionDenied)
	})

	require.NoError(t, queue.RegisterBuffers([][]byte{buffer}))
}

func TestOrdinaryWriteCompletesWhenRegistrationIsDenied(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	file := test.TempFile(t, 0)
	test.LockThread()
	test.RefuseIOUringRegister(t)

	queue, err := uring.New(1)
	require.NoError(t, err)
	test.Cleanup(t, queue)
	require.ErrorIs(t, queue.RegisterFiles([]*os.File{file}), test.ErrPermissionDenied)

	id, err := queue.SubmitWriteAt(file, []byte("ok"), 0)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 2}, result)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "ok", string(content))
}

func TestCloseDrainsFixedWrite(t *testing.T) {
	if !test.IOUringProcess(t, testenv.IncludeFixedIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	path := file.Name()
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	const pages = "page batch"
	require.NoError(t, queue.RegisterBuffers([][]byte{[]byte(pages)}))
	require.NoError(t, file.Close())

	_, err := queue.SubmitWriteFixedAt(0, 0, len(pages), 0)
	require.NoError(t, err)
	runtime.GC()
	require.NoError(t, queue.Close())

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, pages, string(content))
}

func TestExtendedBufferUpdates(t *testing.T) {
	test.RequireLinux74(t)
	queue := test.IOUringQueue(t, 1, testenv.IncludeFixedIO)
	file := test.TempFile(t, 0)
	require.NoError(t, queue.RegisterFiles([]*os.File{file}))
	require.NoError(t, queue.RegisterBuffers([][]byte{nil, []byte("old")}))
	closed := test.TempFile(t, 0)
	require.NoError(t, closed.Close())
	before := test.DescriptorCount(t)
	for _, invalid := range []uring.Buffer{{Data: []byte{}}, {DMABuf: file}, {Target: file}, {Data: []byte("x"), DMABuf: file, Target: file}} {
		n, err := queue.UpdateExtendedBuffers(0, []uring.Buffer{invalid})
		require.ErrorIs(t, err, os.ErrInvalid)
		require.Zero(t, n)
	}
	n, err := queue.UpdateExtendedBuffers(0, []uring.Buffer{{Data: []byte("new")}, {DMABuf: file, Target: closed}})
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, n)
	require.Equal(t, before, test.DescriptorCount(t))
	n, err = queue.UpdateExtendedBuffers(0, []uring.Buffer{{Data: []byte("new")}, {DMABuf: file, Target: file}})
	require.NoError(t, err)
	require.Equal(t, 1, n, "an ordinary file cannot serve as a DMA-BUF")
	require.Equal(t, before, test.DescriptorCount(t))
	for slot := range 2 {
		_, err = queue.SubmitWriteFixedAt(0, slot, 3, int64(slot*3))
		require.NoError(t, err)
		_, err = queue.UpdateExtendedBuffers(slot, []uring.Buffer{{}})
		require.ErrorIs(t, err, test.ErrBusy)
		completion, err := queue.Wait()
		require.NoError(t, err)
		require.NoError(t, completion.Err)
		require.Equal(t, 3, completion.N)
	}
	require.Equal(t, "newold", string(test.ReadAt(t, file, 0, 6)))
	n, err = queue.UpdateExtendedBuffers(0, []uring.Buffer{{}, {}})
	require.NoError(t, err)
	require.Equal(t, 2, n)
	_, err = queue.SubmitReadFixedAt(0, 0, 1, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = queue.SubmitWriteDMABufAt(file, 1, 1, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
}
