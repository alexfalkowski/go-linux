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
	if options.Profile == "request-key" {
		if err := checkRequestKey(); err != nil {
			report.RequestKey = err.Error()
			if !options.Required() && errors.Is(err, os.ErrNotExist) {
				report.Skip = "profile=request-key requires the disposable VM fixture"
				return report, nil
			}

			return report, fmt.Errorf("profile=request-key prerequisite: %w", err)
		}

		report.RequestKey = "fixture installed"
	}
	result := make(chan error, 1)
	go func() {
		result <- probeKeyring()
	}()
	err := <-result
	if err == nil {
		report.KeyringProbe = "available"
		return report, nil
	}

	report.KeyringProbe = err.Error()
	if !options.Required() && keyringUnavailable(err) {
		report.Skip = fmt.Sprintf("profile=%s prerequisite unavailable: %v", options.Profile, err)
		return report, nil
	}

	return report, fmt.Errorf("profile=%s prerequisite: %w", options.Profile, err)
}

func checkRequestKey() error {
	const fixture = "/run/go-linux-request-key"
	var status unix.Stat_t
	if err := unix.Stat(fixture, &status); err != nil {
		return &os.PathError{Op: "stat", Path: fixture, Err: err}
	}
	if status.Uid != 0 || status.Mode&unix.S_IFMT != unix.S_IFREG || status.Mode&0o111 == 0 || status.Mode&0o022 != 0 {
		return errors.New("keyring helper fixture must be a root-owned regular executable")
	}
	return nil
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
	defer func() {
		err = errors.Join(err, ring.Unlink(key))
	}()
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
