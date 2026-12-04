//go:build linux

package testenv

import (
	"errors"
	"fmt"
	"os"

	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"golang.org/x/sys/unix"
)

func checkUserfaultFD(report Report, options Options) (Report, error) {
	if err := probeUserfaultFD(); err != nil {
		report.UserfaultFDProbe = err.Error()
		var call *os.SyscallError
		creationDenied := errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.ENOSYS)
		if creationDenied && errors.As(err, &call) && call.Syscall == "userfaultfd" && !options.Required() {
			report.Skip = "profile=userfaultfd prerequisite unavailable: " + err.Error()
			return report, nil
		}
		return report, fmt.Errorf("profile=userfaultfd prerequisite: %w", err)
	}
	report.UserfaultFDProbe = "available"
	return report, nil
}

func probeUserfaultFD() (err error) {
	// Classify a creation denial before acquiring anything that needs cleanup.
	handler, err := userfaultfd.New(userfaultfd.ThreadID | userfaultfd.ExactAddress)
	if err != nil {
		return err
	}

	page := os.Getpagesize()
	region, err := mmap.Anonymous(page, mmap.Options{Protection: mmap.Read | mmap.Write})
	if err != nil {
		return errors.Join(err, handler.Close())
	}
	defer func() { err = errors.Join(err, handler.Close(), region.Close()) }()

	registration, err := handler.Register(region, 0, page)
	if err != nil {
		return err
	}
	operations := registration.Operations()
	unregisterErr := registration.Unregister()
	const required = userfaultfd.OpCopy | userfaultfd.OpZero | userfaultfd.OpWake
	if operations&required != required {
		return errors.Join(fmt.Errorf("anonymous registration reports operation mask %#x, need %#x", operations, required), unregisterErr)
	}
	return unregisterErr
}
