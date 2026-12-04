//go:build linux

// Package faultaccess supplies native user-mode memory accesses for userfaultfd tests.
// A fault inside a cgo call lets the Go runtime continue scheduling the resolver
// and complete garbage collection while the native thread waits.
package faultaccess

/*
#include <errno.h>
#include <pthread.h>
#include <signal.h>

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
*/
import "C"

import "golang.org/x/sys/unix"

// ReadByte performs a native load at a test-owned mapping address.
func ReadByte(address *byte) byte {
	return byte(C.read_byte((*C.uchar)(address)))
}

// WriteByte blocks signals on the native worker during the store so a signal
// cannot independently resume the writer between a deferred zero and its Wake.
func WriteByte(address *byte, value byte) error {
	if errno := C.write_byte((*C.uchar)(address), C.uchar(value)); errno != 0 {
		return unix.Errno(errno)
	}
	return nil
}
