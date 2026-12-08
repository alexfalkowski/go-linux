//go:build linux

package keyring_test

import (
	"errors"
	"math"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/keyring"
	"github.com/stretchr/testify/require"
)

func TestRequestSearchesCredentialRingsInOrder(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	process, err := keyring.Process.Ensure()
	test.RequireKeyQuota(t, err)
	thread, err := keyring.Thread.Ensure()
	test.RequireKeyQuota(t, err)
	const name = "worker-credential"
	sessionKey, err := session.Add(keyring.User, name, []byte{1})
	test.RequireKeyQuota(t, err)
	processKey, err := process.Add(keyring.User, name, []byte{2})
	test.RequireKeyQuota(t, err)
	threadKey, err := thread.Add(keyring.User, name, []byte{3})
	test.RequireKeyQuota(t, err)

	found, err := keyring.Request(keyring.User, name, 0)
	require.NoError(t, err)
	require.Equal(t, threadKey, found)

	require.NoError(t, thread.Unlink(threadKey))
	found, err = keyring.Request(keyring.User, name, 0)
	require.NoError(t, err)
	require.Equal(t, processKey, found)

	require.NoError(t, process.Unlink(processKey))
	found, err = keyring.Request(keyring.User, name, 0)
	require.NoError(t, err)
	require.Equal(t, sessionKey, found)

	require.NoError(t, session.Unlink(sessionKey))
	found, err = keyring.Request(keyring.User, name, 0)
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, found)
}

func TestRequestLinksToExplicitDestination(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	destination, err := session.New("workload")
	test.RequireKeyQuota(t, err)
	const name = "worker-credential"
	key, err := session.Add(keyring.User, name, []byte{1})
	test.RequireKeyQuota(t, err)

	found, err := keyring.Request(keyring.User, name, destination)
	test.RequireKeyQuota(t, err)
	require.Equal(t, key, found)
	require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, destination))
	require.ElementsMatch(t, []keyring.KeyID{key, keyring.KeyID(destination)}, test.NativeKeyringLinks(t, session))

	require.NoError(t, destination.Unlink(key))
	require.NoError(t, keyring.KeyID(destination).SetPermissions(keyring.Permissions{Owner: keyring.Read | keyring.Search}))
	found, err = keyring.Request(keyring.User, name, destination)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Zero(t, found)
	require.Empty(t, test.NativeKeyringLinks(t, destination))
}

func TestKeyTimeoutExpiresEveryLinkAndCanBeCleared(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	nested, err := session.New("workload")
	test.RequireKeyQuota(t, err)
	expiring, err := session.Add(keyring.User, "short-lived", []byte{1})
	test.RequireKeyQuota(t, err)
	retained, err := session.Add(keyring.User, "retained", []byte{2})
	test.RequireKeyQuota(t, err)
	test.RequireKeyQuota(t, nested.Link(expiring))
	require.NoError(t, expiring.SetPermissions(keyring.Permissions{Possessor: keyring.AllRights, Owner: keyring.Read}))

	require.NoError(t, retained.SetTimeout(2*time.Second))
	require.NoError(t, retained.SetTimeout(0))
	require.NoError(t, expiring.SetTimeout(2*time.Second))
	require.Eventually(t, func() bool {
		_, err := expiring.Read()
		return errors.Is(err, test.ErrKeyExpired) || errors.Is(err, test.ErrNoKey)
	}, 6*time.Second, 20*time.Millisecond, "expired key remained readable")

	found, err := nested.Search(keyring.User, "short-lived")
	require.True(t, errors.Is(err, test.ErrKeyExpired) || errors.Is(err, test.ErrNoKey), "expired key search: %v", err)
	require.Zero(t, found)
	payload, err := retained.Read()
	require.NoError(t, err)
	require.Equal(t, []byte{2}, payload)
}

func TestMoveConflictPreservesBothLinksUntilReplacement(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	source, err := session.New("source")
	test.RequireKeyQuota(t, err)
	destination, err := session.New("destination")
	test.RequireKeyQuota(t, err)
	key, err := source.Add(keyring.User, "worker-credential", []byte{1})
	test.RequireKeyQuota(t, err)
	old, err := destination.Add(keyring.User, "worker-credential", []byte{2})
	test.RequireKeyQuota(t, err)

	require.ErrorIs(t, source.Move(key, destination, keyring.MoveExclusive), test.ErrExists)
	require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, source))
	require.Equal(t, []keyring.KeyID{old}, test.NativeKeyringLinks(t, destination))

	test.RequireKeyQuota(t, source.Move(key, destination, keyring.MoveReplace))
	require.Empty(t, test.NativeKeyringLinks(t, source))
	require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, destination))
	missing, err := source.Search(keyring.User, "worker-credential")
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, missing)
}

func TestRestrictLinksAllowsClearAndRetainsOtherRings(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	workload, err := session.New("workload")
	test.RequireKeyQuota(t, err)
	key, err := session.Add(keyring.User, "shared-credential", []byte{1})
	test.RequireKeyQuota(t, err)
	test.RequireKeyQuota(t, workload.Link(key))
	private, err := workload.Add(keyring.User, "workload-credential", []byte{2})
	test.RequireKeyQuota(t, err)
	other, err := session.Add(keyring.User, "other-credential", []byte{3})
	test.RequireKeyQuota(t, err)

	require.NoError(t, workload.RestrictLinks())
	require.ErrorIs(t, workload.RestrictLinks(), test.ErrExists)
	test.RequireKeyLinkRestricted(t, workload.Link(other))
	test.RequireKeyLinkRestricted(t, session.Move(other, workload, keyring.MoveReplace))
	require.ElementsMatch(t, []keyring.KeyID{key, private}, test.NativeKeyringLinks(t, workload))

	require.NoError(t, workload.Clear())
	require.Empty(t, test.NativeKeyringLinks(t, workload))
	test.RequireKeyLinkRestricted(t, workload.Link(key))
	require.ElementsMatch(t, []keyring.KeyID{keyring.KeyID(workload), key, other}, test.NativeKeyringLinks(t, session))
}

func TestReadsKernelKeyringCapabilitiesAndKeySecurityLabel(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	key, err := session.Add(keyring.User, "worker-credential", []byte{1})
	test.RequireKeyQuota(t, err)

	features, err := keyring.GetCapabilities()
	require.NoError(t, err)
	require.True(t, features.Has(keyring.CapabilityDiscovery), "kernel omitted the discovery bit")
	require.True(t, features.Has(keyring.CapabilityMove), "kernel omitted the move bit")
	require.True(t, features.Has(keyring.CapabilityRestrictLinks), "kernel omitted the restriction bit")
	require.True(t, features.Has(keyring.CapabilityNamespaceRingNames), "kernel omitted the namespace ring names bit")

	label, err := key.SecurityLabel()
	require.NoError(t, err)
	require.Equal(t, test.NativeKeySecurityLabel(t, key), label)
}

func TestRequestRejectsInvalidInputs(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		kind        keyring.Type
		description string
		destination keyring.RingID
	}{
		{name: "empty type", description: "name"},
		{name: "NUL in type", kind: "user\x00other", description: "name"},
		{name: "NUL in description", kind: keyring.User, description: "name\x00other"},
		{name: "negative destination", kind: keyring.User, description: "name", destination: -1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			_, err := keyring.Request(scenario.kind, scenario.description, scenario.destination)

			require.ErrorIs(t, err, os.ErrInvalid)
		})
	}
}

func TestKeyTimeoutRejectsInvalidInputs(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		key     keyring.KeyID
		timeout time.Duration
	}{
		{name: "invalid key"},
		{name: "negative timeout", key: 1, timeout: -time.Second},
		{name: "fractional second", key: 1, timeout: time.Second + time.Millisecond},
		{name: "above Linux limit", key: 1, timeout: (math.MaxUint32 + 1) * time.Second},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			require.ErrorIs(t, scenario.key.SetTimeout(scenario.timeout), os.ErrInvalid)
		})
	}
}

func TestSecurityLabelRejectsZeroKey(t *testing.T) {
	_, err := keyring.KeyID(0).SecurityLabel()

	require.ErrorIs(t, err, os.ErrInvalid)
}

func TestRingLinkControlsRejectZeroRing(t *testing.T) {
	var ring keyring.RingID

	require.ErrorIs(t, ring.Clear(), os.ErrInvalid)
	require.ErrorIs(t, ring.RestrictLinks(), os.ErrInvalid)
}

func TestMoveRejectsInvalidInputs(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		source      keyring.RingID
		key         keyring.KeyID
		destination keyring.RingID
		mode        keyring.MoveMode
	}{
		{name: "unknown mode", source: 1, key: 2, destination: 3, mode: 2},
		{name: "zero destination", source: 1, key: 2},
		{name: "zero key", source: 1, destination: 3},
		{name: "zero source", key: 2, destination: 3},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			err := scenario.source.Move(scenario.key, scenario.destination, scenario.mode)

			require.ErrorIs(t, err, os.ErrInvalid)
		})
	}
}

func TestCapabilitiesReportOnlySetBits(t *testing.T) {
	var features keyring.Capabilities
	require.False(t, features.Has(keyring.CapabilityDiscovery), "empty vectors advertise no capabilities")

	features = keyring.Capabilities{0x80, 0x01, 0x04}
	require.True(t, features.Has(keyring.CapabilityMove), "bit 7 is set")
	require.True(t, features.Has(keyring.CapabilityNamespaceRingNames), "bit 8 is set")
	require.False(t, features.Has(keyring.CapabilityNotifications), "bit 10 is clear")
	require.True(t, features.Has(18), "unknown bit 18 is set")
	require.False(t, features.Has(24), "bit 24 lies beyond the vector")
}
