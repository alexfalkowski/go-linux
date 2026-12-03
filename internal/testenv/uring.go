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

func checkIOUring(report Report, options Options) (Report, error) {
	disabled, err := os.ReadFile("/proc/sys/kernel/io_uring_disabled")
	if err == nil {
		report.IOUringDisabled = strings.TrimSpace(string(disabled))
	}

	failure, err := runIOUringProbe()
	if failure != nil {
		if err == nil && failure.Unavailable && !options.Required() {
			report.IOUringProbe = failure.Message
			report.Skip = "profile=uring needs enabled io_uring and permitted setup and enter syscalls: " + failure.Message
			return report, nil
		}
		err = errors.Join(failure, err)
	}
	if err != nil {
		report.IOUringProbe = err.Error()
		return report, fmt.Errorf("profile=uring operation=positional write: %w", err)
	}
	report.IOUringProbe = "available"
	return report, nil
}

const ioUringProbeArg = "--go-linux-io-uring-probe"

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

func runIOUringProbe() (failure *ioUringProbeError, err error) {
	file, err := os.CreateTemp("", "go-linux-uring-*")
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, file.Close(), os.Remove(file.Name()))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/proc/self/exe", ioUringProbeArg)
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
	if len(os.Args) != 2 || os.Args[1] != ioUringProbeArg {
		return
	}
	file := os.NewFile(3, "io_uring probe")
	err := errors.Join(probeIOUringWrite(file), file.Close())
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
	case "io_uring_setup", "io_uring_enter submit", "io_uring_enter wait":
		return errors.Is(call.Err, unix.EPERM) || errors.Is(call.Err, unix.EACCES) || errors.Is(call.Err, unix.ENOSYS)
	default:
		return false
	}
}

func probeIOUringWrite(file *os.File) (err error) {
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
