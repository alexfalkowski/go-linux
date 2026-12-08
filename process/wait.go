//go:build linux

package process

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/alexfalkowski/go-linux/v7/internal/waitstatus"
	"golang.org/x/sys/unix"
)

// Wait blocks until an eligible child exits and reaps that child. Both normal
// exit and signal termination return a status and nil error. If there are no
// eligible children, it returns ECHILD. Errors return a zero Exit. Syscall
// errors preserve their errno, including EINTR when Linux reports interruption.
//
// Wait can occupy an OS thread while blocked. The caller owns reaping for all
// eligible children. Do not race Wait with Cmd.Wait, os.Process.Wait, or
// pidfd.Process.Wait. Keep ptrace supervision in a separate process. Linux can
// consume a ptrace stop during wait-any. A nonterminal status returns an error
// matching [errors.ErrUnsupported]. Children with nonstandard clone exit
// signals are outside this contract.
func Wait() (Exit, error) {
	return wait(unix.WEXITED)
}

// TryWait reaps one eligible exited child without blocking. If eligible
// children exist but none has exited, it returns a zero Exit, false, and nil.
// If no eligible children remain, it returns a zero Exit, false, and ECHILD.
// The boolean is true only when a child was reaped. Wait's reaping ownership
// and error rules also apply here.
func TryWait() (Exit, bool, error) {
	exit, err := wait(unix.WEXITED | unix.WNOHANG)
	if err != nil {
		return Exit{}, false, err
	}
	return exit, exit.PID != 0, nil
}

// Exit is the termination status of one reaped child.
type Exit struct {
	// PID is the child's numeric ID in the caller's PID namespace. It can be
	// reused as soon as the child is reaped.
	PID int
	// Code is the normal exit code (0 through 255), or -1 for signal termination.
	Code int
	// Signal is the terminating signal, or zero for normal exit.
	Signal syscall.Signal
	// CoreDump reports Linux's CLD_DUMPED status. A core file may be unavailable.
	CoreDump bool
}

func wait(options int) (Exit, error) {
	var info unix.Siginfo
	if err := unix.Waitid(unix.P_ALL, 0, &info, options, nil); err != nil {
		return Exit{}, os.NewSyscallError("waitid", err)
	}

	hasStatus := info.Signo != 0
	if hasStatus && !waitstatus.IsTerminal(info.Code) {
		return Exit{}, fmt.Errorf("waitid returned nonterminal status %d: %w", info.Code, errors.ErrUnsupported)
	}

	return Exit(waitstatus.Decode(&info)), nil
}
