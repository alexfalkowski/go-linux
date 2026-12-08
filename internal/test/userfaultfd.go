//go:build linux

package test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/memfd"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// UserfaultFDSyscall identifies handler acquisition in prerequisite denial tests.
const UserfaultFDSyscall = unix.SYS_USERFAULTFD

// RequireUserfaultFD selects and probes the live userfaultfd profile.
func RequireUserfaultFD(t *testing.T, features userfaultfd.Features) {
	t.Helper()
	requireUserfaultFDProfile(t, "userfaultfd", features)
}

// RequireUserfaultFDFork selects and probes the authorized fork profile.
func RequireUserfaultFDFork(t *testing.T) {
	t.Helper()
	requireUserfaultFDProfile(t, "userfaultfd-fork", userfaultfd.ForkEvents)
}

// UserfaultFDProcess reexecutes the selected test with a hard bound so a
// stranded fault only affects the child. The child owns its mappings.
func UserfaultFDProcess(t *testing.T, features userfaultfd.Features) bool {
	t.Helper()
	return faultProcess(t, "userfaultfd", features)
}

// UserfaultFDForkProcess runs an isolated, time-bounded fork scenario.
func UserfaultFDForkProcess(t *testing.T) bool {
	t.Helper()
	return faultProcess(t, "userfaultfd-fork", userfaultfd.ForkEvents)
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

// FaultFileMapping maps a test-owned memfd with no PTEs installed. The returned
// file permits callers to populate or update the backing without faulting the view.
func FaultFileMapping(t *testing.T, length int) (*memfd.File, *mmap.Region) {
	t.Helper()
	file := Memfd(t, memfd.Options{})
	require.NoError(t, file.Truncate(int64(length)))
	region, err := file.Map(0, length, mmap.Options{Mode: mmap.Shared, Protection: mmap.Read | mmap.Write})
	require.NoError(t, err)
	Cleanup(t, region)
	return file, region
}

// StartFault starts a worker that must block on a fault. Even after a
// failed assertion, release the fault and join the worker before unmapping.
func StartFault[T any](t *testing.T, handler *userfaultfd.Handler, access func() T) <-chan T {
	t.Helper()
	done := make(chan struct{})
	// The subprocess timeout bounds the join. Returning early could let a
	// subsequent mapping cleanup unmap memory still in use by the worker.
	t.Cleanup(func() {
		<-done
	})
	Cleanup(t, handler)

	return Start(t, func() T {
		defer close(done)
		return access()
	})
}

// FaultDescriptors independently observes this process's userfaultfd descriptors.
func FaultDescriptors(t *testing.T) map[int]string {
	t.Helper()
	descriptors := readDescriptors(t)
	for fd, target := range descriptors {
		if !strings.HasSuffix(target, ":[userfaultfd]") {
			delete(descriptors, fd)
		}
	}
	return descriptors
}

// RequireFaultNotificationReady observes the sole test handler's readiness
// without consuming its pending notification.
func RequireFaultNotificationReady(t *testing.T) {
	t.Helper()
	descriptors := FaultDescriptors(t)
	require.Len(t, descriptors, 1)
	for fd := range descriptors {
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}} //nolint:gosec // Linux file descriptors are C ints.
		ready, err := unix.Poll(poll, 5000)
		for err == unix.EINTR {
			ready, err = unix.Poll(poll, 5000)
		}
		require.NoError(t, err)
		require.Equal(t, 1, ready, "the kernel queued a notification")
		require.NotZero(t, poll[0].Revents&unix.POLLIN)
	}
}

// RefuseFaultNegotiation denies ioctls on the calling test thread. Invoke only
// in the bounded subprocess after locking its OS thread.
func RefuseFaultNegotiation(t *testing.T) {
	t.Helper()
	filter := SeccompErrnoFilter(t, unix.SYS_IOCTL, ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// RefuseFaultPoll denies poller registration on a locked test thread after the
// parent handler was created. Invoke only inside the bounded fork process.
func RefuseFaultPoll(t *testing.T) {
	t.Helper()
	filter := SeccompErrnoFilter(t, unix.SYS_EPOLL_CTL, ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

// RefuseFaultWake denies only UFFDIO_WAKE on the locked thread of a bounded child.
func RefuseFaultWake(t *testing.T) {
	t.Helper()
	const wakeRequest = 0x8010aa02 // _IOR(0xaa, 0x02, struct uffdio_range) on amd64 and arm64.
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_IOCTL, Jf: 3},
		{Code: seccomp.LoadWord, K: seccomp.ArgumentsOffset + 8},
		{Code: seccomp.JumpEqual, K: wakeRequest, Jf: 1},
		{Code: seccomp.Return, K: uint32(seccomp.Errno) | uint32(unix.EACCES)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))
}

func requireUserfaultFDProfile(t *testing.T, profile string, features userfaultfd.Features) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != profile {
		t.Skip("live fault scenarios require profile=" + profile)
	}
	options.UserfaultFDFeatures = &features
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}

func faultProcess(t *testing.T, profile string, features userfaultfd.Features) bool {
	t.Helper()
	const marker = "userfaultfd-child"
	if os.Args[len(os.Args)-1] == marker {
		RecordChildCoverage(t)
		return true
	}

	requireUserfaultFDProfile(t, profile, features)
	ctx, command := Command(t, t.Name(), "-test.v", "--", marker)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "%s", output)
	require.NoError(t, err, "%s", output)
	t.Log(string(output))
	return false
}
