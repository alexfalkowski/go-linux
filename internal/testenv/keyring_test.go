//go:build linux

package testenv_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/keyring"
	"github.com/alexfalkowski/go-linux/v2/seccomp"
	"github.com/stretchr/testify/require"
)

func TestKeyringQuotaAfterSuccessfulProbe(t *testing.T) {
	const replay = "propagate-keyring-quota"
	const allocate = "allocate-without-key-quota"
	switch os.Args[len(os.Args)-1] {
	case replay:
		test.RunKeyringChild(t, allocate)
		return
	case allocate:
		ring, err := keyring.Session.Current()
		require.NoError(t, err)
		_, err = ring.New("nested")
		require.ErrorIs(t, err, test.ErrQuotaExceeded)
		test.RequireKeyQuota(t, err)
		return
	}
	if !test.KeyringProcess(t) {
		return
	}

	// Both replays inherit the session and filter from this locked thread.
	// Charge real setup against the outer run's quota policy before selecting either replay's policy.
	_, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	filter := test.SeccompErrnoFilter(t, test.AddKeySyscall, test.ErrQuotaExceeded)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.CallingThread, Privileges: seccomp.SetNoNewPrivileges}))

	t.Setenv("GO_LINUX_TEST_REQUIRED", "false")
	ctx, command := test.Command(t, t.Name(), "-test.v", "--", replay)
	output, err := command.CombinedOutput()
	require.NoError(t, ctx.Err(), "%s", output)
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "\n--- SKIP: "+t.Name()+" (")
	require.Contains(t, string(output), "keyring fixture exhausted key quota: add_key:")

	t.Setenv("GO_LINUX_TEST_REQUIRED", "true")
	ctx, command = test.Command(t, t.Name(), "-test.v", "--", replay)
	output, err = command.CombinedOutput()
	require.NoError(t, ctx.Err(), "%s", output)
	require.Error(t, err)
	require.Contains(t, string(output), "\n--- FAIL: "+t.Name()+" (")
	require.Contains(t, string(output), "add_key: disk quota exceeded")
}

func TestKeyringAddDenialSkipsOnlyOptionalVerification(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	// The probe creates its private session on a separate OS thread.
	filter := test.SeccompErrnoFilter(t, test.AddKeySyscall, test.ErrOperationNotPermitted)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.AllThreads, Privileges: seccomp.SetNoNewPrivileges}))

	optional, err := testenv.Check(testenv.Options{Profile: "keyring"})
	require.NoError(t, err)
	sessionQuota := os.NewSyscallError("keyctl join session keyring", test.ErrQuotaExceeded)
	if optional.KeyringProbe == sessionQuota.Error() {
		require.Contains(t, optional.Skip, optional.KeyringProbe)
		test.RequireKeyQuota(t, sessionQuota)
	}
	require.Contains(t, optional.Skip, "add_key: operation not permitted")

	required, err := testenv.Check(testenv.Options{Profile: "keyring", Prerequisites: testenv.FailUnavailable})
	require.Empty(t, required.Skip)
	if required.KeyringProbe == sessionQuota.Error() {
		require.ErrorIs(t, err, test.ErrQuotaExceeded)
		test.RequireKeyQuota(t, err)
	}
	require.ErrorIs(t, err, test.ErrOperationNotPermitted)
}

func TestKeyringSessionQuotaSkipsOnlyOptionalVerification(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	filter := test.SeccompErrnoFilter(t, test.KeyctlSyscall, test.ErrQuotaExceeded)
	require.NoError(t, filter.Load(seccomp.Options{Synchronization: seccomp.AllThreads, Privileges: seccomp.SetNoNewPrivileges}))

	optional, err := testenv.Check(testenv.Options{Profile: "keyring"})
	require.NoError(t, err)
	require.Contains(t, optional.Skip, "keyctl join session keyring: disk quota exceeded")

	required, err := testenv.Check(testenv.Options{Profile: "keyring", Prerequisites: testenv.FailUnavailable})
	require.ErrorIs(t, err, test.ErrQuotaExceeded)
	require.Empty(t, required.Skip)
}
