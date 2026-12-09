//go:build linux

package testenv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/alexfalkowski/go-linux/v7/eventfd"
	"github.com/alexfalkowski/go-linux/v7/uring"
	"golang.org/x/sys/unix"
)

// RunIOUringProbeChild handles the private re-exec mode of verification
// binaries that call Check with the uring profile. Call it at startup.
func RunIOUringProbeChild() {
	if len(os.Args) != 2 {
		return
	}

	index := slices.Index(ioUringProbeArgs[:], os.Args[1])
	if index < 0 {
		return
	}

	coverage := IOUringCoverage(index) //nolint:gosec // A valid index is a declared coverage mode.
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

// IOUringCoverage selects the I/O required by a verification scenario.
type IOUringCoverage uint8

// AllIO requires positional I/O, scalar and vectored fixed I/O, cancellation, and eventfd notifications.
const AllIO IOUringCoverage = 0

// OrdinaryIO requires positional I/O using caller files and buffers.
const OrdinaryIO IOUringCoverage = 1

// IncludeFixedIO requires ordinary and fixed positional I/O.
const IncludeFixedIO IOUringCoverage = 2

// CancellationIO requires positional I/O and request cancellation.
const CancellationIO IOUringCoverage = 3

// EventFDIO requires positional I/O and completion notifications through eventfd.
const EventFDIO IOUringCoverage = 4

// IncludeFixedVectorIO requires IncludeFixedIO and vectored I/O on the registered buffer.
const IncludeFixedVectorIO IOUringCoverage = 5

var ioUringProbeArgs = [...]string{
	AllIO:                "--go-linux-io-uring-probe",
	OrdinaryIO:           "--go-linux-io-uring-ordinary-probe",
	IncludeFixedIO:       "--go-linux-io-uring-fixed-probe",
	CancellationIO:       "--go-linux-io-uring-cancellation-probe",
	EventFDIO:            "--go-linux-io-uring-eventfd-probe",
	IncludeFixedVectorIO: "--go-linux-io-uring-fixed-vector-probe",
}

// The child classifies the original error tree before crossing the process
// boundary. The parent also checks its own file cleanup before allowing a skip.
type ioUringProbeError struct {
	// Message is the original probe error text.
	Message string `json:"message"`
	// Errno preserves a native error when the probe reported one.
	Errno unix.Errno `json:"errno,omitempty"`
	// Unavailable reports a denied syscall or an unsupported opcode.
	Unavailable bool `json:"unavailable,omitempty"`
}

func (f *ioUringProbeError) Error() string {
	return f.Message
}

func (f *ioUringProbeError) Unwrap() error {
	if f.Errno == 0 {
		return nil
	}
	return f.Errno
}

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

func runIOUringProbe(coverage IOUringCoverage) (failure *ioUringProbeError, err error) {
	if int(coverage) >= len(ioUringProbeArgs) {
		return nil, errors.New("invalid io_uring coverage")
	}

	file, err := os.CreateTemp("", "go-linux-uring-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, file.Close(), os.Remove(file.Name()))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/proc/self/exe", ioUringProbeArgs[coverage])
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

func ioUringUnavailable(err error) bool {
	// The probe joins operation and cleanup errors. A skip requires a single
	// unavailable prerequisite, so a cleanup failure stays visible.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		return len(causes) == 1 && ioUringUnavailable(causes[0])
	}

	var call *os.SyscallError
	if !errors.As(err, &call) {
		return false
	}

	switch call.Syscall {
	case "io_uring_register probe":
		return errors.Is(call.Err, unix.EOPNOTSUPP)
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

	id, err := probeIOUringWrite(queue, file)
	if err != nil {
		return err
	}

	switch coverage {
	case AllIO:
		if err := probeIOUringCancel(queue, id); err != nil {
			return err
		}
		if err := probeIOUringEventFD(queue, file); err != nil {
			return err
		}

		return probeIOUringFixedWrites(queue, file, coverage)
	case IncludeFixedIO, IncludeFixedVectorIO:
		return probeIOUringFixedWrites(queue, file, coverage)
	case CancellationIO:
		return probeIOUringCancel(queue, id)
	case EventFDIO:
		return probeIOUringEventFD(queue, file)
	default:
		return nil
	}
}

func probeIOUringWrite(queue *uring.Queue, file *os.File) (uring.RequestID, error) {
	id, err := queue.SubmitWriteAt(file, []byte{1}, 0)
	if err != nil {
		return 0, err
	}

	if err := checkIOUringWriteCompletion(queue, id); err != nil {
		return 0, err
	}
	return id, nil
}

func probeIOUringEventFD(queue *uring.Queue, file *os.File) (err error) {
	counter, err := eventfd.New(0, eventfd.Default)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, counter.Close())
	}()

	if err := queue.RegisterEventFD(counter); err != nil {
		return err
	}
	if _, err := probeIOUringWrite(queue, file); err != nil {
		return err
	}
	if err := counter.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	if _, err := counter.ReadValue(); err != nil {
		return fmt.Errorf("io_uring eventfd notification: %w", err)
	}

	return queue.UnregisterEventFD()
}

func probeIOUringFixedWrites(queue *uring.Queue, file *os.File, coverage IOUringCoverage) error {
	if err := queue.RegisterFiles([]*os.File{file}); err != nil {
		return err
	}
	buffers := [][]byte{{2}}
	if err := queue.RegisterBuffers(buffers); err != nil {
		return err
	}

	const slot, length, offset = 0, 1, 1
	id, err := queue.SubmitWriteFixedAt(slot, slot, length, offset)
	if err != nil {
		return err
	}
	if err := checkIOUringWriteCompletion(queue, id); err != nil {
		return err
	}
	if coverage == IncludeFixedIO {
		return nil
	}

	id, err = queue.SubmitWritevFixedAt(slot, slot, buffers, offset)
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
