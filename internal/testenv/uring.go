//go:build linux

package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/alexfalkowski/go-linux/v2/uring"
	"golang.org/x/sys/unix"
)

// IOUringCoverage selects the I/O required by a verification scenario.
type IOUringCoverage uint8

// AllIO requires positional I/O, fixed I/O, and cancellation.
const AllIO IOUringCoverage = 0

// OrdinaryIO requires positional I/O using caller files and buffers.
const OrdinaryIO IOUringCoverage = 1

// IncludeFixedIO requires ordinary and fixed positional I/O.
const IncludeFixedIO IOUringCoverage = 2

// CancellationIO requires positional I/O and request cancellation.
const CancellationIO IOUringCoverage = 3

func checkIOUring(report Report, options Options) (Report, error) {
	disabled, err := os.ReadFile("/proc/sys/kernel/io_uring_disabled")
	if err == nil {
		report.IOUringDisabled = strings.TrimSpace(string(disabled))
	}

	failure, err := runIOUringProbe(options.IOUringCoverage)
	if failure != nil {
		if err == nil && failure.Unavailable && !options.Required() {
			report.IOUringProbe = failure.Message
			report.Skip = "profile=uring prerequisite unavailable: " + failure.Message
			return report, nil
		}
		err = errors.Join(failure, err)
	}
	if err != nil {
		report.IOUringProbe = err.Error()
		return report, fmt.Errorf("profile=uring prerequisite: %w", err)
	}
	report.IOUringProbe = "available"
	return report, nil
}

const (
	ioUringProbeArg             = "--go-linux-io-uring-probe"
	ioUringOrdinaryProbeArg     = "--go-linux-io-uring-ordinary-probe"
	ioUringFixedProbeArg        = "--go-linux-io-uring-fixed-probe"
	ioUringCancellationProbeArg = "--go-linux-io-uring-cancellation-probe"
)

// The child classifies the original error tree before crossing the process
// boundary. The parent also checks its own file cleanup before allowing a skip.
type ioUringProbeError struct {
	Message     string     `json:"message"`
	Errno       unix.Errno `json:"errno,omitempty"`
	Unavailable bool       `json:"unavailable,omitempty"`
}

func (f *ioUringProbeError) Error() string { return f.Message }

func (f *ioUringProbeError) Unwrap() error {
	if f.Errno == 0 {
		return nil
	}
	return f.Errno
}

func runIOUringProbe(coverage IOUringCoverage) (failure *ioUringProbeError, err error) {
	file, err := os.CreateTemp("", "go-linux-uring-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, file.Close(), os.Remove(file.Name()))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var command *exec.Cmd
	switch coverage {
	case OrdinaryIO:
		command = exec.CommandContext(ctx, "/proc/self/exe", ioUringOrdinaryProbeArg)
	case AllIO:
		command = exec.CommandContext(ctx, "/proc/self/exe", ioUringProbeArg)
	case IncludeFixedIO:
		command = exec.CommandContext(ctx, "/proc/self/exe", ioUringFixedProbeArg)
	case CancellationIO:
		command = exec.CommandContext(ctx, "/proc/self/exe", ioUringCancellationProbeArg)
	default:
		return nil, errors.New("invalid io_uring coverage")
	}
	command.ExtraFiles = []*os.File{file}
	data, err := command.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("io_uring prerequisite probe: %w", ctx.Err())
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &failure); err != nil {
		return nil, fmt.Errorf("decode io_uring prerequisite result: %w", err)
	}
	return failure, nil
}

// RunIOUringProbeChild handles the private re-exec mode of verification
// binaries that call Check with the uring profile. Call it at startup.
func RunIOUringProbeChild() {
	if len(os.Args) != 2 {
		return
	}
	var coverage IOUringCoverage
	switch os.Args[1] {
	case ioUringOrdinaryProbeArg:
		coverage = OrdinaryIO
	case ioUringProbeArg:
		coverage = AllIO
	case ioUringFixedProbeArg:
		coverage = IncludeFixedIO
	case ioUringCancellationProbeArg:
		coverage = CancellationIO
	default:
		return
	}
	file := os.NewFile(3, "io_uring probe")
	err := errors.Join(probeIOUring(file, coverage), file.Close())
	var failure *ioUringProbeError
	if err != nil {
		failure = &ioUringProbeError{Message: err.Error(), Unavailable: ioUringUnavailable(err)}
		errors.As(err, &failure.Errno)
	}
	if err := json.NewEncoder(os.Stdout).Encode(failure); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func ioUringUnavailable(err error) bool {
	// The probe joins operation and cleanup errors. Only a single denied
	// syscall qualifies for a skip, so a cleanup failure stays visible.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		return len(causes) == 1 && ioUringUnavailable(causes[0])
	}
	var call *os.SyscallError
	if !errors.As(err, &call) {
		return false
	}
	switch call.Syscall {
	case "io_uring_setup", "io_uring_enter submit", "io_uring_enter wait", "io_uring_register":
		return errors.Is(call.Err, unix.EPERM) || errors.Is(call.Err, unix.EACCES) || errors.Is(call.Err, unix.ENOSYS)
	default:
		return false
	}
}

func probeIOUring(file *os.File, coverage IOUringCoverage) (err error) {
	queue, err := uring.New(1)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, queue.Close())
	}()

	id, err := queue.SubmitWriteAt(file, []byte{1}, 0)
	if err != nil {
		return err
	}
	if err := checkIOUringWriteCompletion(queue, id); err != nil {
		return err
	}
	if coverage == AllIO || coverage == CancellationIO {
		if err := probeIOUringCancel(queue, id); err != nil {
			return err
		}
	}
	if coverage == AllIO || coverage == IncludeFixedIO {
		return probeIOUringFixedWrite(queue, file)
	}
	return nil
}

func probeIOUringFixedWrite(queue *uring.Queue, file *os.File) error {
	if err := queue.RegisterFiles([]*os.File{file}); err != nil {
		return err
	}
	if err := queue.RegisterBuffers([][]byte{{2}}); err != nil {
		return err
	}
	const slot, length, offset = 0, 1, 1
	id, err := queue.SubmitWriteFixedAt(slot, slot, length, offset)
	if err != nil {
		return err
	}
	return checkIOUringWriteCompletion(queue, id)
}

func probeIOUringCancel(queue *uring.Queue, target uring.RequestID) error {
	id, err := queue.SubmitCancel(target)
	if err != nil {
		return err
	}
	completion, err := queue.Wait()
	if err != nil {
		return err
	}
	if completion.Err != nil && !errors.Is(completion.Err, unix.ENOENT) {
		return completion.Err
	}
	if completion.ID != id || completion.N != 0 || completion.Err == nil {
		return fmt.Errorf("unexpected cancellation completion %+v", completion)
	}
	return nil
}

func checkIOUringWriteCompletion(queue *uring.Queue, id uring.RequestID) error {
	completion, err := queue.Wait()
	if err != nil {
		return err
	}
	if completion.Err != nil {
		return completion.Err
	}
	if completion.ID != id || completion.N != 1 {
		return fmt.Errorf("unexpected completion ID %d or byte count %d", completion.ID, completion.N)
	}
	return nil
}
