//go:build linux

package uring_test

import (
	"io"
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/uring"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	testenv.RunIOUringProbeChild()
	os.Exit(m.Run())
}

func TestNewRejectsInvalidDepth(t *testing.T) {
	for _, depth := range []int{-1, 0, 32769} {
		queue, err := uring.New(depth)
		require.ErrorIs(t, err, os.ErrInvalid)
		require.Nil(t, queue)
	}
}

func TestZeroQueue(t *testing.T) {
	var queue uring.Queue

	_, err := queue.Wait()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, queue.Close(), os.ErrInvalid)
}

func TestPositionalReadCompletesWithShortCount(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("abcdef")
	require.NoError(t, err)

	buffer := make([]byte, 6)
	id, err := queue.SubmitReadAt(file, buffer, 3)
	require.NoError(t, err)

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 3}, result)
	require.Equal(t, "def", string(buffer[:result.N]))

	offset, err := file.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.EqualValues(t, 6, offset)
}

func TestWriteAtUsesRequestedOffsetOnAppendFile(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	_, err := file.WriteString("abc")
	require.NoError(t, err)
	appendFile, err := os.OpenFile(file.Name(), os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	test.Cleanup(t, appendFile)

	id, err := queue.SubmitWriteAt(appendFile, []byte("X"), 1)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 1}, result)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "aXc", string(content))
}

func TestOperationErrorIsReportedInCompletion(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	readOnly := test.OpenFile(t, file.Name())

	id, err := queue.SubmitWriteAt(readOnly, []byte("x"), 0)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, id, result.ID)
	require.Zero(t, result.N)
	require.ErrorIs(t, result.Err, test.ErrBadDescriptor)
}

func TestQueueCapacityIncludesUnreadCompletions(t *testing.T) {
	queue := test.IOUringQueue(t, 3, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	pending := make(map[uring.RequestID]struct{})
	for offset := range int64(3) {
		id, err := queue.SubmitWriteAt(file, []byte("x"), offset)
		require.NoError(t, err)
		require.NotContains(t, pending, id)
		pending[id] = struct{}{}
	}

	id, err := queue.SubmitWriteAt(file, []byte("x"), 3)
	require.ErrorIs(t, err, uring.ErrQueueFull)
	require.Zero(t, id)

	result, err := queue.Wait()
	require.NoError(t, err)
	require.Contains(t, pending, result.ID)
	require.NoError(t, result.Err)
	delete(pending, result.ID)

	id, err = queue.SubmitWriteAt(file, []byte("x"), 3)
	require.NoError(t, err)
	require.NotEqual(t, result.ID, id)
	require.NotContains(t, pending, id)
	pending[id] = struct{}{}
	for range 3 {
		result, err := queue.Wait()
		require.NoError(t, err)
		require.Contains(t, pending, result.ID)
		require.NoError(t, result.Err)
		delete(pending, result.ID)
	}

	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestSubmissionRejectsInvalidArgumentsWithoutFillingQueue(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	reader, _ := test.Pipe(t)
	buffer := make([]byte, 1)

	_, err := queue.SubmitReadAt(nil, buffer, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = queue.SubmitReadAt(file, nil, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = queue.SubmitReadAt(file, buffer, -1)
	require.ErrorIs(t, err, os.ErrInvalid)
	before := test.Descriptors(t)

	_, err = queue.SubmitReadAt(reader, buffer, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Equal(t, before, test.Descriptors(t))

	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestSubmittedRequestSurvivesCallerFileCloseAndGC(t *testing.T) {
	queue := test.IOUringQueue(t, 8, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	path := file.Name()
	pending := make(map[uring.RequestID]struct{})
	for index := range int64(8) {
		id, err := queue.SubmitWriteAt(file, []byte{byte(index + 'a')}, index)
		require.NoError(t, err)
		pending[id] = struct{}{}
		runtime.GC()
	}
	require.NoError(t, file.Close())

	for range 8 {
		result, err := queue.Wait()
		require.NoError(t, err)
		require.Contains(t, pending, result.ID)
		require.Equal(t, uring.Completion{ID: result.ID, N: 1}, result)
		delete(pending, result.ID)
	}

	content, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "abcdefgh", string(content))
}

func TestCloseDrainsAndReleasesDescriptors(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	file := test.TempFile(t, 0)
	before := test.Descriptors(t)
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	test.CloseOnExec(t, test.NewDescriptor(t, before))
	_, err := queue.SubmitWriteAt(file, []byte("done"), 0)
	require.NoError(t, err)

	require.NoError(t, queue.Close())
	require.Equal(t, before, test.Descriptors(t))

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "done", string(content))
	_, err = queue.Wait()
	require.ErrorIs(t, err, os.ErrClosed)
	require.ErrorIs(t, queue.Close(), os.ErrClosed)
}

func TestCloseCanRaceWait(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	buffer := make([]byte, 1)
	id, err := queue.SubmitReadAt(file, buffer, 0)
	require.NoError(t, err)

	closed := make(chan error, 1)
	go func() {
		closed <- queue.Close()
	}()
	result, err := queue.Wait()
	if err != nil {
		require.ErrorIs(t, err, os.ErrClosed)
	} else {
		require.Equal(t, uring.Completion{ID: id, N: 1}, result)
	}
	require.NoError(t, test.Receive(t, closed))
}

func TestSubmissionDescriptorExhaustionLeavesQueueEmpty(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	test.ExhaustDescriptors(t)

	id, err := queue.SubmitReadAt(file, make([]byte, 1), 0)
	require.Zero(t, id)
	require.ErrorIs(t, err, test.ErrTooManyOpenFiles)

	_, err = queue.Wait()
	require.ErrorIs(t, err, uring.ErrNoPending)
}

func TestRejectedSubmissionLeavesQueueReusable(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	queue := test.IOUringQueue(t, 2, testenv.OrdinaryIO)
	file := test.TempFile(t, 0)
	rejected := []byte("rejected")

	test.LockedThread(t, func() {
		test.RefuseIOUringEnter(t)
		id, err := queue.SubmitWriteAt(file, rejected, 8)
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Zero(t, id)
	})

	id, err := queue.SubmitWriteAt(file, []byte("ok"), 0)
	require.NoError(t, err)
	result, err := queue.Wait()
	require.NoError(t, err)
	require.Equal(t, uring.Completion{ID: id, N: 2}, result)

	content, err := os.ReadFile(file.Name())
	require.NoError(t, err)
	require.Equal(t, "ok", string(content))
	runtime.KeepAlive(rejected)
}

func TestCloseRetriesOnlyTheMappingThatFailed(t *testing.T) {
	if !test.IOUringProcess(t, testenv.OrdinaryIO) {
		return
	}

	before := test.IOUringMappingCount(t)
	descriptors := test.Descriptors(t)
	const depth = 16
	queue := test.IOUringQueue(t, depth, testenv.OrdinaryIO)
	ringFD := test.NewDescriptor(t, descriptors)
	require.Equal(t, before+2, test.IOUringMappingCount(t))

	test.LockedThread(t, func() {
		test.RefuseIOUringEntriesUnmap(t, depth)
		require.ErrorIs(t, queue.Close(), test.ErrPermissionDenied)
	})
	require.Equal(t, before+1, test.IOUringMappingCount(t))
	require.Equal(t, descriptors, test.Descriptors(t))

	file := test.TempFile(t, 0)
	require.Equal(t, ringFD, test.FileDescriptor(t, file))
	_, err := queue.SubmitWriteAt(file, []byte("x"), 0)
	require.ErrorIs(t, err, os.ErrClosed)
	_, err = queue.Wait()
	require.ErrorIs(t, err, os.ErrClosed)

	require.NoError(t, queue.Close())
	require.Equal(t, before, test.IOUringMappingCount(t))
	_, err = file.Stat()
	require.NoError(t, err)
	require.ErrorIs(t, queue.Close(), os.ErrClosed)
}

func TestSubmissionRejectsClosedFile(t *testing.T) {
	queue := test.IOUringQueue(t, 1, testenv.OrdinaryIO)
	file := test.TempFile(t, 1)
	require.NoError(t, file.Close())

	id, err := queue.SubmitReadAt(file, make([]byte, 1), 0)
	require.ErrorIs(t, err, os.ErrClosed)
	require.Zero(t, id)
}
