//go:build linux

package socket

import (
	"os"

	"golang.org/x/sys/unix"
)

// Linux 7.4 asm-generic/socket.h and include/linux/socket.h.
const (
	soPassPIDFDThread = 86
	soPeerPIDFDThread = 87
	scmPIDFDThread    = 5
)

// EnablePassThread enables SO_PASSPIDFD_THREAD on Unix sockets. Enable it
// before sending and use ReceiveThread to retain each sender reference.
// Ordinary Receive discards thread references and can report control truncation.
func (c *Conn) EnablePassThread() error { return c.unixOption(soPassPIDFDThread, optionEnabled) }

// DisablePassThread disables thread pidfd delivery on a Unix socket.
func (c *Conn) DisablePassThread() error { return c.unixOption(soPassPIDFDThread, optionDisabled) }

// PeerThread returns an owned close-on-exec pidfd for the thread that created
// the Unix pair. This can differ from the thread that sends a message.
// The caller must close it. Other families match os.ErrInvalid.
func (c *Conn) PeerThread() (*Thread, error) {
	if c.family != unix.AF_UNIX {
		return nil, socketError("getsockopt", os.ErrInvalid)
	}
	var descriptor int
	get := func(fd int) error {
		var err error
		descriptor, err = unix.GetsockoptInt(fd, unix.SOL_SOCKET, soPeerPIDFDThread)
		return err
	}
	if err := c.control("getsockopt", get); err != nil {
		return nil, err
	}
	return &Thread{file: os.NewFile(uintptr(descriptor), "socket-peer-thread")}, nil
}

// ReceiveThread receives a Unix message like Receive and returns the thread
// identified by SCM_PIDFD_THREAD. This is normally the sending thread. A
// privileged peer can specify another PID through SCM_CREDENTIALS, so the
// reference alone cannot authenticate the sender.
//
// The caller closes the thread separately from the maxFiles rights. A missing
// control returns nil, including when delivery is disabled. Errors transfer no
// references. A pidfd allocation error can also match EMSGSIZE when Linux
// truncates ancillary data or more than maxFiles rights arrive.
func (c *Conn) ReceiveThread(p []byte, maxFiles int) (Message, *Thread, error) {
	if c.family != unix.AF_UNIX {
		return Message{}, nil, socketError("recvmsg", os.ErrInvalid)
	}
	var thread *Thread
	message, err := c.receive(p, maxFiles, &thread)
	if err != nil {
		if thread != nil {
			thread.Close()
		}
		return message, nil, err
	}
	return message, thread, nil
}

// Thread owns a Linux thread pidfd. Use through a pointer. IDs and Close are
// safe concurrently. A zero value owns nothing and reports os.ErrInvalid.
type Thread struct{ file *os.File }

// IDs returns the thread ID and thread-group ID in the caller's PID namespace
// via PIDFD_GET_INFO. Lookup can fail after thread exit. Numeric IDs can be reused.
func (t *Thread) IDs() (tid, tgid int, err error) {
	if t == nil || t.file == nil {
		return 0, 0, os.ErrInvalid
	}
	conn, err := t.file.SyscallConn()
	if err != nil {
		return 0, 0, err
	}
	info := unix.PidfdInfo{Mask: unix.PIDFD_INFO_PID}
	var callErr error
	inspect := func(fd uintptr) { callErr = unix.IoctlPidfdInfo(int(fd), &info) }
	if err := conn.Control(inspect); err != nil {
		return 0, 0, os.ErrClosed
	}
	if callErr != nil {
		return 0, 0, os.NewSyscallError("PIDFD_GET_INFO", callErr)
	}
	return int(info.Pid), int(info.Tgid), nil
}

// Close releases the pidfd. It has no effect on the referenced thread.
func (t *Thread) Close() error {
	if t == nil || t.file == nil {
		return os.ErrInvalid
	}
	return t.file.Close()
}
