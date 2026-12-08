//go:build linux

package testenv_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/stretchr/testify/require"
)

func TestPerfOpenDenialSkipsOnlyOptionalVerification(t *testing.T) {
	if !test.SeccompProcess(t) {
		return
	}

	test.RecordChildCoverage(t)
	test.LockThread()
	filter := test.SeccompErrnoFilter(t, test.PerfEventOpenSyscall, test.ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))

	optional, err := testenv.Check(testenv.Options{Profile: "perf"})
	require.NoError(t, err)
	require.Contains(t, optional.Skip, "open a task clock with kernel and hypervisor exclusions")

	required, err := testenv.Check(testenv.Options{Profile: "perf", Prerequisites: testenv.FailUnavailable})
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Empty(t, required.Skip)
}
