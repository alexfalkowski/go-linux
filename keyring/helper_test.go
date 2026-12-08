//go:build linux

package keyring_test

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/keyring"
	"github.com/stretchr/testify/require"
)

func TestRequestCalloutUsesExplicitDestination(t *testing.T) {
	if !test.RequestKeyProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	destination, err := session.New("workload")
	test.RequireKeyQuota(t, err)
	previous, err := keyring.SetDefaultRequestDestination(keyring.RequestThread)
	test.RequireKeyQuota(t, err)
	defer restoreRequestDestination(t, previous)
	thread, err := keyring.Thread.Current()
	require.NoError(t, err)

	const name = "go-linux-keyring-fixture-explicit"
	_, err = keyring.Request(keyring.User, name, 0)
	require.ErrorIs(t, err, test.ErrNoKey)
	key, err := keyring.RequestWithCallout(keyring.User, name, "instantiate", destination)
	test.RequireKeyQuota(t, err)
	require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, destination))
	require.Empty(t, test.NativeKeyringLinks(t, thread))
	payload, err := key.Read()
	require.NoError(t, err)
	require.Equal(t, "fixture credential", string(payload))

	_, err = key.AssumeAuthority()
	require.ErrorIs(t, err, test.ErrNoKey)
	err = key.Instantiate([]byte("replacement"), keyring.CompleteWithoutLink)
	require.ErrorIs(t, err, test.ErrOperationNotPermitted)
}

func TestEmptyCalloutConstructsInThreadDefault(t *testing.T) {
	if !test.RequestKeyProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	current, err := keyring.DefaultRequestDestination()
	require.NoError(t, err)
	previous, err := keyring.SetDefaultRequestDestination(keyring.RequestThread)
	test.RequireKeyQuota(t, err)
	require.Equal(t, current, previous)
	defer restoreRequestDestination(t, previous)
	current, err = keyring.DefaultRequestDestination()
	require.NoError(t, err)
	require.Equal(t, keyring.RequestThread, current)
	thread, err := keyring.Thread.Current()
	require.NoError(t, err)

	key, err := keyring.RequestWithCallout(keyring.User, "go-linux-keyring-fixture-empty", "", 0)
	test.RequireKeyQuota(t, err)
	require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, thread))
	require.Empty(t, test.NativeKeyringLinks(t, session))
	payload, err := key.Read()
	require.NoError(t, err)
	require.Equal(t, "empty callout", string(payload))
}

func TestRequestHelperCanReleaseAndReassumeAuthority(t *testing.T) {
	if !test.RequestKeyProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	key, err := keyring.RequestWithCallout(keyring.User, "go-linux-keyring-fixture-authority", "release", session)
	test.RequireKeyQuota(t, err)
	payload, err := key.Read()
	require.NoError(t, err)
	require.Equal(t, "authority restored", string(payload))
}

func TestRejectedRequestCachesErrnoUntilExpiry(t *testing.T) {
	if !test.RequestKeyProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	const name = "go-linux-keyring-fixture-rejected"

	key, err := keyring.RequestWithCallout(keyring.User, name, "reject", session)
	test.SkipKeyQuota(t, err)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Zero(t, key)
	negative := test.NativeKeyringLinks(t, session)
	require.Len(t, negative, 1)

	key, err = keyring.RequestWithCallout(keyring.User, name, "instantiate", session)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Zero(t, key)
	require.Equal(t, negative, test.NativeKeyringLinks(t, session))
	requireConstructionAfterExpiry(t, session, name, negative[0], test.ErrPermissionDenied)
}

func TestNegatedRequestCachesNoKeyUntilExpiry(t *testing.T) {
	if !test.RequestKeyProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	const name = "go-linux-keyring-fixture-negated"

	key, err := keyring.RequestWithCallout(keyring.User, name, "negate", session)
	test.SkipKeyQuota(t, err)
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, key)
	negative := test.NativeKeyringLinks(t, session)
	require.Len(t, negative, 1)

	key, err = keyring.RequestWithCallout(keyring.User, name, "instantiate", session)
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, key)
	require.Equal(t, negative, test.NativeKeyringLinks(t, session))
	requireConstructionAfterExpiry(t, session, name, negative[0], test.ErrNoKey)
}

func TestRequestHelperControlsRejectInvalidInputs(t *testing.T) {
	_, err := keyring.RequestWithCallout("", "name", "callout", 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = keyring.RequestWithCallout(keyring.User, "name", "callout\x00suffix", 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = keyring.RequestWithCallout(keyring.User, "name", "", -1)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = keyring.SetDefaultRequestDestination(keyring.RequestDestination(6))
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = keyring.KeyID(0).AssumeAuthority()
	require.ErrorIs(t, err, os.ErrInvalid)

	key := keyring.KeyID(1)
	require.ErrorIs(t, key.Instantiate(nil, -1), os.ErrInvalid)
	require.ErrorIs(t, key.Reject(0, time.Second, keyring.CompleteWithoutLink), os.ErrInvalid)
	require.ErrorIs(t, key.Reject(test.ErrNoKey, time.Millisecond, keyring.CompleteWithoutLink), os.ErrInvalid)
	require.ErrorIs(t, key.Negate((math.MaxUint32+1)*time.Second, keyring.CompleteToRequestor), os.ErrInvalid)
}

func restoreRequestDestination(t *testing.T, destination keyring.RequestDestination) {
	t.Helper()
	_, err := keyring.SetDefaultRequestDestination(destination)
	require.NoError(t, err)
}

func requireConstructionAfterExpiry(t *testing.T, session keyring.RingID, name string, negative keyring.KeyID, cachedError error) {
	t.Helper()
	// Stay on the requesting thread. The fixture caches errors for three seconds;
	// Linux's fallback after an unsuccessful helper lasts sixty seconds.
	deadline := time.Now().Add(8 * time.Second)
	for {
		key, err := keyring.RequestWithCallout(keyring.User, name, "instantiate", session)
		require.True(t, time.Now().Before(deadline), "cached %v did not expire in time", cachedError)
		if err != nil {
			test.SkipKeyQuota(t, err)
			require.ErrorIs(t, err, cachedError)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		require.NotEqual(t, negative, key)
		require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, session))
		payload, err := key.Read()
		require.NoError(t, err)
		require.Equal(t, "fixture credential", string(payload))
		return
	}
}
