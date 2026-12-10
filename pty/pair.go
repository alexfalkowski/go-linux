//go:build linux

package pty

import (
	"os"

	"golang.org/x/sys/unix"
)

// Open acquires a matched pseudoterminal master and slave on the devpts
// instance reached through /dev/ptmx. It unlocks the slave and opens it by
// handle using [TIOCGPTPEER], so only the multiplexer needs a visible path.
//
// Both files are read-write, blocking, and atomically close-on-exec. Opening
// the pair does not acquire a controlling terminal for the calling process.
// The caller owns each file and must close each one independently.
//
// Errors preserve errno. On error, both results are nil and any acquired
// descriptor is closed.
//
// [TIOCGPTPEER]: https://man7.org/linux/man-pages/man2/TIOCGPTPEER.2const.html
func Open() (master, slave *os.File, err error) {
	const (
		multiplexer = "/dev/ptmx"
		flags       = unix.O_RDWR | unix.O_NOCTTY | unix.O_CLOEXEC
	)
	masterFD, err := unix.Open(multiplexer, flags, 0)
	if err != nil {
		return nil, nil, &os.PathError{Op: "open", Path: multiplexer, Err: err}
	}

	err = unix.IoctlSetPointerInt(masterFD, unix.TIOCSPTLCK, 0)
	if err != nil {
		_ = unix.Close(masterFD)
		return nil, nil, os.NewSyscallError("TIOCSPTLCK", err)
	}

	slaveFD, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(masterFD), unix.TIOCGPTPEER, flags)
	if errno != 0 {
		_ = unix.Close(masterFD)
		return nil, nil, os.NewSyscallError("TIOCGPTPEER", errno)
	}

	return os.NewFile(uintptr(masterFD), multiplexer), os.NewFile(slaveFD, "pty slave"), nil
}
