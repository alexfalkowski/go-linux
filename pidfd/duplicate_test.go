//go:build linux

package pidfd_test

import (
	"io"
	"math"
	"os"
	"sync"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/pidfd"
	"github.com/stretchr/testify/require"
)

func TestDuplicateFileRejectsInvalidFileNumbers(t *testing.T) {
	process := test.Process(t, os.Getpid())

	for _, number := range []int{-1, 1 << 32} {
		file, err := process.DuplicateFile(number)
		test.NoResource(t, file, err, os.ErrInvalid)
	}
}

func TestDuplicateFileRejectsUnavailableProcessHandles(t *testing.T) {
	closed := test.Process(t, os.Getpid())
	require.NoError(t, closed.Close())

	for _, scenario := range []struct {
		name    string
		process *pidfd.Process
		err     error
	}{
		{name: "zero handle", process: &pidfd.Process{}, err: os.ErrInvalid},
		{name: "closed handle", process: closed, err: os.ErrClosed},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			file, err := scenario.process.DuplicateFile(0)
			test.NoResource(t, file, err, scenario.err)
		})
	}
}

func TestDuplicateFileSharesOffsetAndLeavesTargetFileOpen(t *testing.T) {
	test.RequireFileChildDuplication(t)
	source := test.TempFile(t, 0)
	_, err := source.WriteAt([]byte("prefixremaining"), 0)
	require.NoError(t, err)
	child, input, output := test.StartFileChild(t, source, test.DumpableFileChild)
	require.NoError(t, source.Close())
	process, err := pidfd.OpenProcess(child.Process)
	require.NoError(t, err)
	test.Cleanup(t, process)

	file, err := process.DuplicateFile(test.FileChildNumber)
	require.NoError(t, err)
	test.Cleanup(t, file)
	require.NoError(t, process.Close())

	prefix := make([]byte, len("prefix"))
	_, err = io.ReadFull(file, prefix)
	require.NoError(t, err)
	require.Equal(t, "prefix", string(prefix))
	require.NoError(t, file.Close())

	require.NoError(t, input.Close())
	remaining, err := io.ReadAll(output)
	require.NoError(t, err)
	require.NoError(t, child.Wait())
	require.Equal(t, "remaining", string(remaining))
}

func TestDuplicateFileSharesStatusFlagsAndClosesOnExec(t *testing.T) {
	test.RequireFileChildDuplication(t)
	source := test.TempFile(t, 0)
	child, _, _ := test.StartFileChild(t, source, test.DumpableFileChild)
	process := test.Process(t, child.Process.Pid)

	file, err := process.DuplicateFile(test.FileChildNumber)
	require.NoError(t, err)
	test.Cleanup(t, file)
	duplicateNumber := test.FileDescriptor(t, file)
	sourceNumber := test.FileDescriptor(t, source)
	flags := test.DescriptorFlags(t, sourceNumber)
	require.Equal(t, flags, test.DescriptorFlags(t, duplicateNumber))
	test.CloseOnExec(t, duplicateNumber)

	test.EnableAppend(t, source)
	appendFlags := test.DescriptorFlags(t, sourceNumber)
	require.NotEqual(t, flags, appendFlags)
	require.Equal(t, appendFlags, test.DescriptorFlags(t, duplicateNumber))
}

func TestDuplicateFileReturnsEBADFForUnopenedFileNumber(t *testing.T) {
	test.RequireFileChildDuplication(t)
	child, _, _ := test.StartFileChild(t, test.TempFile(t, 0), test.DumpableFileChild)
	process := test.Process(t, child.Process.Pid)
	before := test.Descriptors(t)

	file, err := process.DuplicateFile(math.MaxInt32)
	test.NoResource(t, file, err, test.ErrBadDescriptor)
	require.Equal(t, before, test.Descriptors(t))
}

func TestDuplicateFileSurvivesTargetExitAndNewCallsReturnESRCH(t *testing.T) {
	test.RequireFileChildDuplication(t)
	const payload = "worker report"
	source := test.TempFile(t, 0)
	_, err := source.WriteAt([]byte(payload), 0)
	require.NoError(t, err)
	child, input, output := test.StartFileChild(t, source, test.DumpableFileChild)
	process := test.Process(t, child.Process.Pid)

	file, err := process.DuplicateFile(test.FileChildNumber)
	require.NoError(t, err)
	test.Cleanup(t, file)

	require.NoError(t, input.Close())
	_, err = io.Copy(io.Discard, output)
	require.NoError(t, err)
	require.NoError(t, child.Wait())

	missing, err := process.DuplicateFile(test.FileChildNumber)
	test.NoResource(t, missing, err, test.ErrNoProcess)
	contents := make([]byte, len(payload))
	_, err = file.ReadAt(contents, 0)
	require.NoError(t, err)
	require.Equal(t, payload, string(contents))
}

func TestDuplicateFileRespectsPtracePermission(t *testing.T) {
	const supervisor = "pidfd-ptrace-supervisor"
	if os.Args[len(os.Args)-1] != supervisor {
		test.RequireFileChildDuplication(t)
		ctx, command := test.Command(t, t.Name(), "--", supervisor)
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err())
		require.NoError(t, err, "permission fixture: %s", output)
		return
	}

	child, _, _ := test.StartFileChild(t, test.TempFile(t, 0), test.NonDumpableFileChild)
	process := test.Process(t, child.Process.Pid)
	test.DropPtraceCapability(t)

	file, err := process.DuplicateFile(test.FileChildNumber)
	test.NoResource(t, file, err, test.ErrOperationNotPermitted)
}

func TestDuplicateFileReturnsNoFileWhenDescriptorTableIsFull(t *testing.T) {
	const limited = "pidfd-duplicate-limit"
	if os.Args[len(os.Args)-1] != limited {
		test.RequireFileChildDuplication(t)
		ctx, command := test.Command(t, t.Name(), "--", limited)
		output, err := command.CombinedOutput()
		require.NoError(t, ctx.Err())
		require.NoError(t, err, "descriptor limit fixture: %s", output)
		return
	}

	child, _, _ := test.StartFileChild(t, test.TempFile(t, 0), test.DumpableFileChild)
	process := test.Process(t, child.Process.Pid)
	freeSlot := test.ExhaustDescriptors(t)

	file, err := process.DuplicateFile(test.FileChildNumber)
	test.NoResource(t, file, err, test.ErrTooManyOpenFiles)

	available := freeSlot()
	file, err = process.DuplicateFile(test.FileChildNumber)
	require.NoError(t, err)
	test.Cleanup(t, file)
	require.Equal(t, available, test.FileDescriptor(t, file))
}

func TestDuplicateFileCanRaceWithClosingProcessHandle(t *testing.T) {
	test.RequireFileChildDuplication(t)
	source := test.TempFile(t, 1)
	child, _, _ := test.StartFileChild(t, source, test.DumpableFileChild)
	process := test.Process(t, child.Process.Pid)

	const callers = 16
	start := make(chan struct{})
	results := make(chan test.ReadResult[*os.File], callers)
	var group sync.WaitGroup
	for range callers {
		group.Go(func() {
			<-start
			file, err := process.DuplicateFile(test.FileChildNumber)
			results <- test.ReadResult[*os.File]{Value: file, Err: err}
		})
	}
	close(start)
	closeErr := process.Close()
	group.Wait()
	close(results)

	for result := range results {
		if result.Err != nil {
			test.NoResource(t, result.Value, result.Err, os.ErrClosed)
			continue
		}

		test.Cleanup(t, result.Value)
		info, err := result.Value.Stat()
		require.NoError(t, err)
		original, err := source.Stat()
		require.NoError(t, err)
		require.True(t, os.SameFile(original, info))
		require.NoError(t, result.Value.Close())
	}
	require.NoError(t, closeErr)
}

func TestDuplicateFileExample(t *testing.T) {
	test.RequireFileChildDuplication(t)
	test.RequireExampleOutput(t, ExampleProcess_DuplicateFile, "worker report")
}

func TestFileChild(t *testing.T) {
	test.RunFileChild(t)
}
