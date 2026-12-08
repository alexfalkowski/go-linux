//go:build linux

package testenv

import (
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/alexfalkowski/go-linux/v2/keyring"
	"golang.org/x/sys/unix"
)

func checkKeyring(report Report, options Options) (Report, error) {
	result := make(chan error, 1)
	go func() { result <- probeKeyring() }()
	err := <-result
	if err == nil {
		report.KeyringProbe = "available"
		return report, nil
	}
	report.KeyringProbe = err.Error()
	if !options.Required() && keyringUnavailable(err) {
		report.Skip = "profile=keyring prerequisite unavailable: " + err.Error()
		return report, nil
	}
	return report, fmt.Errorf("profile=keyring prerequisite: %w", err)
}

func keyringUnavailable(err error) bool {
	// A denied probe operation qualifies for a skip only when cleanup succeeded.
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		causes := joined.Unwrap()
		return len(causes) == 1 && keyringUnavailable(causes[0])
	}
	var call *os.SyscallError
	if !errors.As(err, &call) {
		return false
	}
	unavailable := errors.Is(call.Err, unix.ENOSYS) || errors.Is(call.Err, unix.EPERM) || errors.Is(call.Err, unix.EACCES)
	switch call.Syscall {
	case "keyctl join session keyring", "add_key":
		return unavailable || errors.Is(call.Err, unix.EDQUOT)
	case "keyctl search", "request_key":
		return unavailable
	default:
		return false
	}
}

func probeKeyring() (err error) {
	// Retire the OS thread when the probe exits so its credential change
	// never reaches a caller or another goroutine.
	runtime.LockOSThread()
	ring, err := keyring.NewSession()
	if err != nil {
		runtime.UnlockOSThread()
		return err
	}
	const name = "go-linux-keyring-probe"
	key, err := ring.Add(keyring.User, name, []byte{1})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, ring.Unlink(key)) }()
	found, err := ring.Search(keyring.User, name)
	if err != nil {
		return err
	}
	if found != key {
		return errors.New("private keyring search returned a different key ID")
	}
	requested, err := keyring.Request(keyring.User, name, 0)
	if err != nil {
		return err
	}
	if requested != key {
		return errors.New("private keyring request returned a different key ID")
	}
	return nil
}
