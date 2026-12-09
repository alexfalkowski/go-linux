//go:build linux

package pidfd

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/alexfalkowski/go-linux/v7/epoll"
	"github.com/alexfalkowski/go-linux/v7/internal/waitstatus"
	"golang.org/x/sys/unix"
)

// Open acquires a process (thread-group leader) handle using [pidfd_open(2)].
// The caller owns the result and must close it. pid must be positive and fit
// Linux's signed 32-bit PID type; invalid values match os.ErrInvalid.
//
// The descriptor is atomically close-on-exec. Acquisition by numeric PID can
// race with exit, reaping, and PID reuse: Open cannot establish that pid still
// names an earlier intended process. Once acquired, the handle cannot retarget
// a reused PID. Kernel errors retain their errno through errors.Is/errors.As.
//
// [pidfd_open(2)]: https://man7.org/linux/man-pages/man2/pidfd_open.2.html
func Open(pid int) (*Process, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return nil, &os.PathError{Op: "pidfd_open", Path: "pidfd", Err: os.ErrInvalid}
	}

	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil, &os.PathError{Op: "pidfd_open", Path: "pidfd", Err: err}
	}

	return Adopt(os.NewFile(uintptr(fd), "pidfd"))
}

// OpenProcess acquires an independently owned handle to process. It borrows
// process only during this call and duplicates its stable native handle while
// os.Process.WithHandle protects its lifetime. It never looks up a numeric PID,
// signals, reaps, releases, or otherwise consumes process. The caller must close
// the result and retain the original wait owner.
//
// A nil process matches os.ErrInvalid. Unavailable handles match os.ErrNoHandle;
// released or waited processes preserve WithHandle's errors. There is no PID
// fallback. Acquisition failures return nil and close every acquired descriptor.
func OpenProcess(process *os.Process) (*Process, error) {
	if process == nil {
		return nil, os.ErrInvalid
	}

	var (
		fd           int
		duplicateErr error
	)
	err := process.WithHandle(func(handle uintptr) {
		fd, duplicateErr = unix.FcntlInt(handle, unix.F_DUPFD_CLOEXEC, 0)
	})
	if err != nil {
		return nil, err
	}
	if duplicateErr != nil {
		return nil, os.NewSyscallError("fcntl", duplicateErr)
	}

	return Adopt(os.NewFile(uintptr(fd), "pidfd"))
}

// Adopt takes exclusive ownership of file immediately, including on failure.
// If validation or construction fails, it closes file before returning the
// error. The caller must not use or close file after calling Adopt, or use it
// concurrently with Adopt. Descriptor status flags are never changed.
//
// file must be a close-on-exec process pidfd. Linux 7.0 [pidfs] identity and
// fcntl flags are checked without signaling the target or requiring permission
// to signal it. Nil, other file types, thread pidfds, O_PATH descriptors, and
// missing close-on-exec match os.ErrInvalid. A closed file matches os.ErrClosed.
// Blocking and nonblocking pidfds are accepted; their status flags and any
// preexisting file deadlines are left unchanged. Waits use separate polling.
//
// Use OpenProcess to borrow an os.Process safely. Never adopt a borrowed
// descriptor. Adoption grants no additional reaping or signaling rights.
// The adopted file retains its kernel close behavior, including any autokill
// policy set at creation. See [pidfd_open(2)] for process-handle semantics.
//
// [pidfs]: https://github.com/torvalds/linux/blob/v7.0/fs/pidfs.c
// [pidfd_open(2)]: https://man7.org/linux/man-pages/man2/pidfd_open.2.html
func Adopt(file *os.File) (*Process, error) {
	if file == nil {
		return nil, os.ErrInvalid
	}

	process := &Process{file: file}
	err := process.control("adopt", func(fd int) error {
		var stat unix.Statfs_t
		if err := unix.Fstatfs(fd, &stat); err != nil {
			return err
		}
		if stat.Type != unix.PID_FS_MAGIC {
			return os.ErrInvalid
		}

		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
		if err != nil {
			return err
		}
		if flags&(unix.PIDFD_THREAD|unix.O_PATH) != 0 {
			return os.ErrInvalid
		}

		flags, err = unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			return err
		}
		if flags&unix.FD_CLOEXEC == 0 {
			return os.ErrInvalid
		}
		return nil
	})
	if err != nil {
		file.Close()
		return nil, err
	}

	wake, err := newWakeFile()
	if err != nil {
		file.Close()
		return nil, err
	}

	process.wake = wake
	return process, nil
}

// Process owns a process pidfd and a private eventfd for close interruption.
// Its methods are safe for concurrent use; do not copy a Process after first
// use. The zero value owns nothing and its methods match os.ErrInvalid. Nil
// receivers are unsupported. See Close for descriptor release semantics. Valid
// operations after Close match os.ErrClosed.
//
// WaitReady observers may all succeed. Wait callers compete with each other
// and external reapers: only one can consume child status, and the others
// receive ECHILD. An operation already in a syscall may finish when Close
// overlaps it; Close cannot undo a signal or a completed reap.
type Process struct {
	file   *os.File
	wake   *os.File
	closed atomic.Bool
}

// Signal sends signal to the referenced process using [pidfd_send_signal(2)].
// Zero checks existence and permission without delivering a signal. Negative
// or overflowing signal numbers fail with EINVAL; other invalid numbers and
// permission checks are left to Linux. EPERM and ESRCH retain their identity.
// No process-group or thread signaling mode is exposed.
//
// [pidfd_send_signal(2)]: https://man7.org/linux/man-pages/man2/pidfd_send_signal.2.html
func (p *Process) Signal(signal syscall.Signal) error {
	return p.control("pidfd_send_signal", func(fd int) error {
		if signal < 0 || signal > math.MaxInt32 {
			return unix.EINVAL
		}

		return unix.PidfdSendSignal(fd, signal, nil, 0)
	})
}

// DuplicateFile acquires a close-on-exec duplicate of fileNumber in the
// target process using [pidfd_getfd(2)]. The returned file shares the target's
// open file description, including its offset and status flags. The caller
// owns the result and must close it. Either file may be closed independently,
// and the duplicate remains usable after the process handle is closed.
//
// A negative or overflowing file number matches os.ErrInvalid. Linux checks
// ptrace attach permissions and security policy on each call. Kernel errors
// retain their errno, including EPERM for denied access, EBADF for an unopened
// file number, and ESRCH if the target has exited and dropped its file table.
// A file number can be reused by the target, so coordinate its lifetime if
// the duplicate must refer to a particular file. A call overlapping Close
// may still succeed. An error returns no file.
//
// [pidfd_getfd(2)]: https://man7.org/linux/man-pages/man2/pidfd_getfd.2.html
func (p *Process) DuplicateFile(fileNumber int) (*os.File, error) {
	var duplicate int
	err := p.control("pidfd_getfd", func(fd int) error {
		if fileNumber < 0 || fileNumber > math.MaxInt32 {
			return os.ErrInvalid
		}

		var err error
		duplicate, err = unix.PidfdGetfd(fd, fileNumber, 0)
		return err
	})
	if err != nil {
		return nil, err
	}

	return os.NewFile(uintptr(duplicate), "pidfd-file"), nil
}

// WaitReady waits for [pidfd_open(2)] exit readiness without consuming child
// status. It also succeeds after reaping, and can observe non-children.
// Readiness means the last thread has exited; it does not grant reaping rights.
// Repeated calls succeed while the handle remains open and ready.
//
// Close interrupts pending waits with os.ErrClosed. There is no context or
// deadline API. Each blocked caller uses a kernel poll wait and can occupy an
// OS thread; no background goroutine is started. Existing deadlines on an
// adopted os.File do not affect this wait.
//
// [pidfd_open(2)]: https://man7.org/linux/man-pages/man2/pidfd_open.2.html
func (p *Process) WaitReady() error {
	return p.control("poll", func(fd int) error {
		conn, err := p.wake.SyscallConn()
		if err != nil {
			return err
		}

		var pollErr error
		err = conn.Control(func(wakeFD uintptr) {
			// Linux descriptor allocation is bounded by the signed-int fd ABI.
			//nolint:gosec // Both values are live kernel descriptors held by RawConn.Control.
			fds := []unix.PollFd{
				{Fd: int32(fd), Events: unix.POLLIN},
				{Fd: int32(wakeFD), Events: unix.POLLIN},
			}
			for {
				if p.closed.Load() {
					pollErr = os.ErrClosed
					return
				}

				_, pollErr = unix.Poll(fds, -1)
				if errors.Is(pollErr, unix.EINTR) {
					continue
				}

				if p.closed.Load() {
					pollErr = os.ErrClosed
				}

				if pollErr == nil && fds[0].Revents&(unix.POLLIN|unix.POLLHUP) == 0 {
					pollErr = unix.EIO
				}

				return
			}
		})
		if err != nil {
			return os.ErrClosed
		}
		return pollErr
	})
}

// Register observes process exit through poller with [epoll.Poller.Add]'s
// interest, validation, and error semantics. epoll.Readable reports exit
// readiness, which persists after reaping. Linux also reports epoll.Hangup
// after reaping. Use epoll.Readable|epoll.OneShot to receive a single event
// per arm. Registration preserves the caller's existing reaping responsibility.
//
// The registration owns its own pidfd reference. Close it or its poller to
// stop observing the process. Closing p leaves existing registrations active.
// Closing the registration or poller leaves p open. A registration can hold
// the last reference to an adopted pidfd with a kernel autokill policy.
// A valid call overlapping Close may succeed or return os.ErrClosed. A nil poller,
// zero process, or unknown interests match os.ErrInvalid. Failure returns nil.
func (p *Process) Register(poller *epoll.Poller, interests epoll.Events) (*epoll.Registration, error) {
	if poller == nil {
		return nil, os.ErrInvalid
	}

	return poller.Add(p.file, interests)
}

// Wait reaps an eligible child using [waitid(2)] with P_PIDFD and WEXITED.
// Normal exit and signal termination both return an Exit with nil error.
// A non-child or an already reaped child returns ECHILD, including when another
// concurrent waiter wins. Status is not cached. Errors return a zero Exit.
//
// The caller must own reaping. For an exec.Cmd child, use WaitReady or Register
// to observe exit and Cmd.Wait to reap and finish pipe cleanup. For an
// os.StartProcess child, choose one wait owner. After this method reaps,
// call os.Process.Release.
// Traced children and stop/continue notifications are outside this contract.
//
// Wait uses nonblocking status checks plus WaitReady. Close interrupts pending
// readiness waits; a status check that already began may still reap. No raw
// blocking waitid is used, regardless of an adopted descriptor's status flags.
//
// [waitid(2)]: https://man7.org/linux/man-pages/man2/waitid.2.html
func (p *Process) Wait() (Exit, error) {
	for {
		var info unix.Siginfo
		err := p.control("waitid", func(fd int) error {
			for {
				err := unix.Waitid(unix.P_PIDFD, fd, &info, unix.WEXITED|unix.WNOHANG, nil)
				if !errors.Is(err, unix.EINTR) {
					return err
				}
			}
		})
		if err != nil {
			return Exit{}, err
		}

		exit := waitstatus.Decode(&info)
		if exit.PID != 0 {
			return Exit{Code: exit.Code, Signal: exit.Signal, CoreDump: exit.CoreDump}, nil
		}

		if err := p.WaitReady(); err != nil {
			return Exit{}, err
		}
	}
}

// Close releases both owned descriptors and interrupts pending local waits.
// Repeated Close matches os.ErrClosed. Close performs no explicit signal or
// reap. An adopted autokill pidfd follows its kernel policy on last close.
func (p *Process) Close() error {
	if p.file == nil {
		return os.ErrInvalid
	}
	if p.closed.Swap(true) {
		return os.ErrClosed
	}

	// Leave the wake record unread so every concurrent poll waiter sees it.
	var record [8]byte
	binary.NativeEndian.PutUint64(record[:], 1)

	_, err := p.wake.Write(record[:])
	return errors.Join(err, p.file.Close(), p.wake.Close())
}

func (p *Process) control(op string, operation func(int) error) error {
	if p.file == nil {
		return os.ErrInvalid
	}
	if p.closed.Load() {
		return &os.PathError{Op: op, Path: "pidfd", Err: os.ErrClosed}
	}

	conn, err := p.file.SyscallConn()
	if err != nil {
		return err
	}

	var syscallErr error
	err = conn.Control(func(fd uintptr) {
		syscallErr = operation(int(fd))
	})
	if err != nil {
		return &os.PathError{Op: op, Path: "pidfd", Err: os.ErrClosed}
	}
	if syscallErr != nil {
		return &os.PathError{Op: op, Path: "pidfd", Err: syscallErr}
	}
	return nil
}

// Exit describes child termination returned by Wait. Its zero value describes
// normal exit with code zero; consult Wait's error before using the result.
type Exit struct {
	// Code is the normal exit code (0–255), or -1 for signal termination.
	Code int
	// Signal is the terminating signal, or zero after normal exit.
	Signal syscall.Signal
	// CoreDump reports Linux's CLD_DUMPED status. It does not guarantee that
	// a core file was written or made accessible to the caller.
	CoreDump bool
}

// newWakeFile owns acquisition cleanup and verifies polling before the wake
// file can participate in the process owner's wait/close protocol.
func newWakeFile() (*os.File, error) {
	fd, err := unix.Eventfd(0, unix.EFD_CLOEXEC|unix.EFD_NONBLOCK)
	if err != nil {
		return nil, &os.PathError{Op: "eventfd2", Path: "eventfd", Err: err}
	}

	file := os.NewFile(uintptr(fd), "eventfd")
	if err := file.SetDeadline(time.Time{}); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
