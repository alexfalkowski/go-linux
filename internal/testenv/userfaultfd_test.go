//go:build linux

package testenv_test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
	"github.com/alexfalkowski/go-linux/v7/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestUserfaultFDOpenDenialSkipsOnlyOptionalVerification(t *testing.T) {
	if !test.SeccompProcess(t) {
		return
	}

	test.RecordChildCoverage(t)
	test.LockThread()
	filter := test.SeccompErrnoFilter(t, test.UserfaultFDSyscall, test.ErrPermissionDenied)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))

	for _, profile := range []string{"userfaultfd", "userfaultfd-fork"} {
		optional, err := testenv.Check(testenv.Options{Profile: profile})
		require.NoError(t, err, profile)
		require.Contains(t, optional.Skip, "userfaultfd: permission denied", profile)

		required, err := testenv.Check(testenv.Options{Profile: profile, Prerequisites: testenv.FailUnavailable})
		require.ErrorIs(t, err, test.ErrPermissionDenied, profile)
		require.Empty(t, required.Skip, profile)
	}
}

func TestOptionalMissingPageProbeWorksWithoutWriteProtectionWake(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	test.LockThread()
	test.RefuseFaultWake(t)

	var features userfaultfd.Features
	options := testenv.Options{Profile: "userfaultfd", UserfaultFDFeatures: &features}
	optional, err := testenv.Check(options)
	require.NoError(t, err)
	require.Empty(t, optional.Skip)
}

func TestOptionalUserfaultFDProbeSkipsUnofferedFeatures(t *testing.T) {
	test.RequireUserfaultFD(t, 0)
	handler := test.FaultHandler(t, 0)
	unavailable := ^handler.Capabilities().Features
	require.NotZero(t, unavailable)

	report, err := testenv.Check(testenv.Options{Profile: "userfaultfd", UserfaultFDFeatures: &unavailable})
	require.NoError(t, err)
	require.Contains(t, report.Skip, "kernel does not offer requested feature bits")
}
