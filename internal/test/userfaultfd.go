//go:build linux

package test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// UserfaultFDSyscall identifies handler acquisition in prerequisite denial tests.
const UserfaultFDSyscall = unix.SYS_USERFAULTFD

// RequireUserfaultFD selects and probes the live userfaultfd profile.
func RequireUserfaultFD(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "userfaultfd" {
		t.Skip("live fault scenarios require profile=userfaultfd")
	}
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}

// UserfaultFDProcess reexecutes the selected test with a hard bound so a
// stranded fault only affects the child. The child owns its mappings.
func UserfaultFDProcess(t *testing.T) bool {
	t.Helper()
	const marker = "userfaultfd-child"
	if os.Args[len(os.Args)-1] == marker {
		RecordChildCoverage(t)
		return true
	}
	RequireUserfaultFD(t)
	ctx, command := Command(t, t.Name(), "-test.v", "--", marker)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "%s", output)
	require.NoError(t, err, "%s", output)
	t.Log(string(output))
	return false
}

// FaultHandler creates a handler with cleanup and a bounded event read.
func FaultHandler(t *testing.T, features userfaultfd.Features) *userfaultfd.Handler {
	t.Helper()
	handler, err := userfaultfd.New(features)
	require.NoError(t, err)
	Cleanup(t, handler)
	require.NoError(t, handler.SetReadDeadline(time.Now().Add(5*time.Second)))
	return handler
}

// StartFault starts a worker that must block on a missing page. Even after a
// failed assertion, release the fault and join the worker before unmapping.
func StartFault[T any](t *testing.T, handler *userfaultfd.Handler, access func() T) <-chan T {
	t.Helper()
	done := make(chan struct{})
	// The subprocess timeout bounds the join. Returning early could let a
	// subsequent mapping cleanup unmap memory still in use by the worker.
	t.Cleanup(func() { <-done })
	Cleanup(t, handler)

	return Start(t, func() T {
		defer close(done)
		return access()
	})
}

// FaultDescriptors independently observes this process's userfaultfd descriptors.
func FaultDescriptors(t *testing.T) map[int]string {
	t.Helper()
	descriptors := Descriptors(t)
	for fd, target := range descriptors {
		if !strings.HasSuffix(target, ":[userfaultfd]") {
			delete(descriptors, fd)
		}
	}
	return descriptors
}

// RefuseFaultNegotiation denies ioctls on the calling test thread. Invoke only
// in the bounded subprocess after locking its OS thread.
func RefuseFaultNegotiation(t *testing.T) {
	t.Helper()
	filter := SeccompErrnoFilter(t, unix.SYS_IOCTL, ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}
