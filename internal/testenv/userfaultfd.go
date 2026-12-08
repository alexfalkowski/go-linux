//go:build linux

package testenv

import (
	"errors"
	"fmt"
	"os"

	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/userfaultfd"
	"golang.org/x/sys/unix"
)

func checkUserfaultFD(report Report, options Options) (Report, error) {
	if options.Profile == "userfaultfd-fork" {
		return checkUserfaultFDFork(report, options)
	}

	missing, err := probeUserfaultFD(options)
	if err != nil {
		report.UserfaultFDProbe = err.Error()
		if !options.Required() && userfaultFDOpenUnavailable(err) {
			report.Skip = "profile=userfaultfd prerequisite unavailable: " + err.Error()
			return report, nil
		}

		return report, fmt.Errorf("profile=userfaultfd prerequisite: %w", err)
	}
	if missing != 0 {
		report.UserfaultFDProbe = fmt.Sprintf("kernel does not offer requested feature bits %#x", missing)
		report.Skip = "profile=userfaultfd prerequisite unavailable: " + report.UserfaultFDProbe
		return report, nil
	}

	report.UserfaultFDProbe = "available"
	return report, nil
}

func checkUserfaultFDFork(report Report, options Options) (Report, error) {
	handler, err := userfaultfd.New(userfaultfd.ForkEvents)
	if err != nil {
		report.UserfaultFDProbe = err.Error()
		reason := "profile=userfaultfd-fork requires user-mode userfaultfd and CAP_SYS_PTRACE in the initial user namespace"
		var call *os.SyscallError
		forkDenied := errors.As(err, &call) && call.Syscall == "UFFDIO_API" && errors.Is(call.Err, unix.EPERM)
		if !options.Required() && (userfaultFDOpenUnavailable(err) || forkDenied) {
			report.Skip = reason + ": " + err.Error()
			return report, nil
		}

		return report, fmt.Errorf("%s: %w", reason, err)
	}

	if err := handler.Close(); err != nil {
		return report, err
	}

	report.UserfaultFDProbe = "fork events available"
	return report, nil
}

func userfaultFDOpenUnavailable(err error) bool {
	var call *os.SyscallError
	if !errors.As(err, &call) || call.Syscall != "userfaultfd" {
		return false
	}

	return errors.Is(call.Err, unix.EPERM) || errors.Is(call.Err, unix.EACCES) || errors.Is(call.Err, unix.ENOSYS)
}

func probeUserfaultFD(options Options) (userfaultfd.Features, error) {
	if options.UserfaultFDFeatures != nil && !options.Required() {
		// Discover offered bits without requesting optional features. The
		// selected scenario negotiates its own features and exercises its range.
		handler, err := userfaultfd.New(0)
		if err != nil {
			return 0, err
		}

		missing := *options.UserfaultFDFeatures &^ handler.Capabilities().Features
		return missing, handler.Close()
	}

	return 0, probeUserfaultFDRanges()
}

func probeUserfaultFDRanges() (err error) {
	const features = userfaultfd.ThreadID | userfaultfd.ExactAddress | userfaultfd.WriteProtectFaults |
		userfaultfd.WriteProtectUnpopulated | userfaultfd.WriteProtectShmemHugetlb |
		userfaultfd.MissingShmem | userfaultfd.MinorShmem |
		userfaultfd.RemapEvents | userfaultfd.RemoveEvents | userfaultfd.UnmapEvents
	handler, err := userfaultfd.New(features)
	if err != nil {
		return err
	}

	page := os.Getpagesize()
	region, err := mmap.Anonymous(page, mmap.Options{Protection: mmap.Read | mmap.Write})
	if err != nil {
		return errors.Join(err, handler.Close())
	}

	shared, err := mmap.Anonymous(page, mmap.Options{Mode: mmap.Shared, Protection: mmap.Read | mmap.Write})
	if err != nil {
		return errors.Join(err, handler.Close(), region.Close())
	}
	defer func() {
		err = errors.Join(err, handler.Close(), shared.Close(), region.Close())
	}()

	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Missing|userfaultfd.WriteProtect)
	if err != nil {
		return err
	}

	const required = userfaultfd.OpCopy | userfaultfd.OpZero | userfaultfd.OpWake | userfaultfd.OpWriteProtect
	operations := registration.Operations()
	if operations&required != required {
		return fmt.Errorf("anonymous registration reports operation mask %#x, need %#x", operations, required)
	}

	if err := registration.Unregister(); err != nil {
		return err
	}

	registration, err = handler.RegisterWithModes(shared, 0, page, userfaultfd.Minor|userfaultfd.WriteProtect)
	if err != nil {
		return err
	}

	const requiredShared = userfaultfd.OpContinue | userfaultfd.OpWake | userfaultfd.OpWriteProtect
	operations = registration.Operations()
	if operations&requiredShared != requiredShared {
		return fmt.Errorf("shmem registration reports operation mask %#x, need %#x", operations, requiredShared)
	}

	return registration.Unregister()
}
