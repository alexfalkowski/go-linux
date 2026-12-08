//go:build linux

// Package faultaccess supplies native user-mode memory accesses for userfaultfd tests.
// A fault inside a cgo call lets the Go runtime continue scheduling the resolver
// and complete garbage collection while the native thread waits.
package faultaccess

/*
#define _GNU_SOURCE
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <sys/syscall.h>
#include <unistd.h>

static unsigned char read_byte(volatile unsigned char *address) {
	return *address;
}

static int write_byte(volatile unsigned char *address, unsigned char value) {
	sigset_t blocked, previous;
	if (sigfillset(&blocked) != 0)
		return errno;
	int err = pthread_sigmask(SIG_BLOCK, &blocked, &previous);
	if (err != 0)
		return err;
	*address = value;
	return pthread_sigmask(SIG_SETMASK, &previous, NULL);
}

static pid_t fork_read_byte(volatile unsigned char *address, int inherited, int output) {
	// Linux can pause fork until the Go reader handles its notification.
	// Avoid libc's atfork handlers and locks while the resolver is running.
	pid_t pid = syscall(SYS_clone, SIGCHLD, 0UL, 0UL, 0UL, 0UL);
	if (pid != 0)
		return pid;

	// Only async-signal-safe calls are permitted before _exit in this child.
	struct sigaction action = { .sa_handler = SIG_DFL };
	sigemptyset(&action.sa_mask);
	sigset_t unblocked;
	sigemptyset(&unblocked);
	sigaddset(&unblocked, SIGALRM);
	if (sigaction(SIGALRM, &action, NULL) != 0 ||
	    sigprocmask(SIG_UNBLOCK, &unblocked, NULL) != 0)
		_exit(1);
	alarm(10);
	if (close(inherited) != 0)
		_exit(1);
	unsigned char value = *address;
	_exit(write(output, &value, 1) == 1 ? 0 : 1);
}
*/
import "C"

import "golang.org/x/sys/unix"

// ReadByte performs a native load at a test-owned mapping address.
func ReadByte(address *byte) byte {
	return byte(C.read_byte((*C.uchar)(address)))
}

// WriteByte blocks signals on the native worker during the store so a signal
// cannot independently resume the writer before a deferred Wake.
func WriteByte(address *byte, value byte) error {
	if errno := C.write_byte((*C.uchar)(address), C.uchar(value)); errno != 0 {
		return unix.Errno(errno)
	}
	return nil
}

// ForkReadByte starts a native child that closes the inherited parent handler,
// reads the test page, and reports one byte before exiting.
func ForkReadByte(address *byte, inherited, output int) (int, error) {
	pid, err := C.fork_read_byte((*C.uchar)(address), C.int(inherited), C.int(output))
	if pid < 0 {
		return 0, err
	}

	return int(pid), nil
}
