//go:build linux

package landlock_test

import (
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/capability"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/landlock"
	"github.com/alexfalkowski/go-linux/v7/namespace"
	"github.com/stretchr/testify/require"
)

func TestPermissionRulesRejectUnknownAndUnhandledMembers(t *testing.T) {
	ruleset, err := landlock.NewWithPermissions(landlock.Config{}, 1<<63)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, ruleset)
	fs := test.LandlockRuleset(t, landlock.Config{HandledFS: landlock.ReadFile})
	require.ErrorIs(t, fs.AddNamespaces(namespace.UTS), os.ErrInvalid)
	require.ErrorIs(t, fs.AddCapabilities(capability.Chown), os.ErrInvalid)
	require.ErrorIs(t, fs.QuietNamespaceDenials(namespace.UTS), os.ErrInvalid)
	require.ErrorIs(t, fs.QuietCapabilityDenials(capability.Chown), os.ErrInvalid)
}

func TestPermissionRulesRestrictNamespaceAndCapabilityUse(t *testing.T) {
	test.LandlockAvailable(t, 12)
	current, err := capability.Current()
	require.NoError(t, err)
	const needed = capability.SysAdmin | capability.Chown
	if current.Effective&needed != needed {
		t.Skip("requires CAP_SYS_ADMIN and CAP_CHOWN in the guest")
	}
	if !test.LandlockProcess(t) {
		return
	}
	test.LockThread()
	path, _ := test.LandlockFiles(t)
	require.NoError(t, os.Chown(path, 1, -1))
	require.NoError(t, os.Chown(path, 0, -1))
	require.NoError(t, namespace.Unshare(namespace.IPC))

	ruleset, err := landlock.NewWithPermissions(landlock.Config{}, landlock.NamespaceUse|landlock.CapabilityUse)
	require.NoError(t, err)
	test.Cleanup(t, ruleset)
	require.ErrorIs(t, ruleset.AddNamespaces(0), os.ErrInvalid)
	require.ErrorIs(t, ruleset.AddCapabilities(0), os.ErrInvalid)
	require.ErrorIs(t, ruleset.AddNamespaces(1<<31|1), os.ErrInvalid)
	require.ErrorIs(t, ruleset.AddCapabilities(1<<63), os.ErrInvalid)
	require.ErrorIs(t, ruleset.QuietNamespaceDenials(0), os.ErrInvalid)
	require.ErrorIs(t, ruleset.QuietCapabilityDenials(0), os.ErrInvalid)
	require.ErrorIs(t, ruleset.QuietNamespaceDenials(namespace.IPC|1), os.ErrInvalid)
	require.ErrorIs(t, ruleset.QuietCapabilityDenials(capability.Chown|1<<63), os.ErrInvalid)
	require.NoError(t, ruleset.AddNamespaces(namespace.UTS))
	require.NoError(t, ruleset.AddCapabilities(capability.SysAdmin|capability.DACOverride|capability.Fowner))
	require.NoError(t, ruleset.QuietNamespaceDenials(namespace.IPC))
	require.NoError(t, ruleset.QuietCapabilityDenials(capability.Chown))
	require.NoError(t, ruleset.Restrict(landlock.Options{Synchronization: landlock.CallingThread, Privileges: landlock.SetNoNewPrivileges}))
	require.NoError(t, ruleset.Close())
	require.ErrorIs(t, ruleset.QuietNamespaceDenials(namespace.IPC), os.ErrClosed)
	require.ErrorIs(t, ruleset.QuietCapabilityDenials(capability.Chown), os.ErrClosed)
	require.NoError(t, namespace.Unshare(namespace.UTS))
	require.ErrorIs(t, namespace.Unshare(namespace.IPC), os.ErrPermission)
	require.ErrorIs(t, os.Chown(path, 1, -1), os.ErrPermission)
}
