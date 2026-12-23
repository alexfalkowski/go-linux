//go:build linux

package keyring_test

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/keyring"
	"github.com/stretchr/testify/require"
)

func TestPrivateSessionIsInheritedByWorker(t *testing.T) {
	const inherited = "inherited-private-keyring"
	if os.Args[len(os.Args)-1] == inherited {
		checkInheritedSession(t)
		return
	}
	if !test.KeyringProcess(t) {
		return
	}

	first, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	second, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	require.NotEqual(t, first, second)
	require.Equal(t, second, test.NativeSessionRing(t))

	current, err := keyring.Session.Current()
	require.NoError(t, err)
	require.Equal(t, second, current)
	ensured, err := keyring.Session.Ensure()
	test.RequireKeyQuota(t, err)
	require.Equal(t, second, ensured)
	key, err := second.Add(keyring.User, "child-credential", []byte{1})
	test.RequireKeyQuota(t, err)
	require.NoError(t, key.SetPermissions(keyring.Permissions{Possessor: keyring.Search}))

	test.RunKeyringChild(t, strconv.FormatInt(int64(second), 10), inherited)
}

func checkInheritedSession(t *testing.T) {
	t.Helper()
	test.LockThread()
	id, err := strconv.ParseInt(os.Args[len(os.Args)-2], 10, 32)
	require.NoError(t, err)
	session := test.NativeSessionRing(t)
	require.EqualValues(t, id, session)
	key, err := session.Search(keyring.User, "child-credential")
	require.NoError(t, err)
	payload, err := key.Read()
	require.NoError(t, err)
	require.Equal(t, []byte{1}, payload)
	_, err = keyring.NewSession()
	test.RequireKeyQuota(t, err)
	payload, err = key.Read()
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Nil(t, payload)
}

func TestThreadAndProcessRingsRequireExplicitCreation(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	_, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	thread, err := keyring.Thread.Current()
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, thread)
	process, err := keyring.Process.Current()
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, process)

	thread, err = keyring.Thread.Ensure()
	test.RequireKeyQuota(t, err)
	process, err = keyring.Process.Ensure()
	test.RequireKeyQuota(t, err)
	require.NotEqual(t, thread, process)
	currentThread, err := keyring.Thread.Current()
	require.NoError(t, err)
	require.Equal(t, thread, currentThread)
	currentProcess, err := keyring.Process.Current()
	require.NoError(t, err)
	require.Equal(t, process, currentProcess)
}

func TestKernelRingLookupPreservesSession(t *testing.T) {
	test.RequireLinux74(t)
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	for _, ring := range []struct {
		selector keyring.KernelRing
		name     string
	}{
		{keyring.BPF, ".bpf"},
		{keyring.DMVerity, ".dm-verity"},
		{keyring.FSVerity, ".fs-verity"},
	} {
		want, lookupErr := test.NativeKernelRing(t, ring.name)
		id, err := ring.selector.Resolve()
		require.ErrorIs(t, err, lookupErr, ring.name)
		require.Equal(t, want, id, ring.name)
		t.Logf("%s lookup returned ID %d and error %v", ring.name, id, err)
	}
	require.Equal(t, session, test.NativeSessionRing(t))
}

func TestKeyPayloadUpdatesAndDescription(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	ring, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	const name = "synthetic;credential;;"
	key, err := ring.Add(keyring.User, name, []byte{0, 7, 255})
	test.RequireKeyQuota(t, err)
	metadata, err := key.Describe()
	require.NoError(t, err)
	require.Equal(t, keyring.User, metadata.Type)
	require.Equal(t, name, metadata.Name)
	require.EqualValues(t, os.Geteuid(), metadata.UID)
	require.EqualValues(t, os.Getegid(), metadata.GID)

	payload, err := key.Read()
	require.NoError(t, err)
	require.Equal(t, []byte{0, 7, 255}, payload)
	want := bytes.Repeat([]byte{0, 21, 255}, 400)
	test.RequireKeyQuota(t, key.Update(want))
	updated, err := key.Read()
	require.NoError(t, err)
	require.Equal(t, want, updated)
	require.Equal(t, []byte{0, 7, 255}, payload)

	sameKey, err := ring.Add(keyring.User, name, []byte{9})
	test.RequireKeyQuota(t, err)
	require.Equal(t, key, sameKey)
	updated, err = sameKey.Read()
	require.NoError(t, err)
	require.Equal(t, []byte{9}, updated)

	require.ErrorIs(t, key.Update(nil), test.ErrInvalidArgument)
	updated, err = key.Read()
	require.NoError(t, err)
	require.Equal(t, []byte{9}, updated)
}

func TestLogonKeyPayloadStaysInKernel(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	ring, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	rejected, err := ring.Add(keyring.Logon, "missing-prefix", []byte{1})
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.Zero(t, rejected)
	_, err = ring.Search(keyring.Logon, "missing-prefix")
	require.ErrorIs(t, err, test.ErrNoKey)

	key, err := ring.Add(keyring.Logon, "worker:synthetic", []byte{1, 2})
	test.RequireKeyQuota(t, err)
	found, err := ring.Search(keyring.Logon, "worker:synthetic")
	require.NoError(t, err)
	require.Equal(t, key, found)
	payload, err := key.Read()
	require.ErrorIs(t, err, test.ErrNotSupported)
	require.Nil(t, payload)
}

func TestUnlinkLeavesOtherLinksAndRemovesTheLastOne(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	session, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	source, err := session.New("source")
	test.RequireKeyQuota(t, err)
	destination, err := session.New("destination")
	test.RequireKeyQuota(t, err)
	foundRing, err := session.Search(keyring.Ring, "destination")
	require.NoError(t, err)
	require.Equal(t, keyring.KeyID(destination), foundRing)
	const name = "synthetic"
	key, err := source.Add(keyring.User, name, []byte{1})
	test.RequireKeyQuota(t, err)

	found, err := session.Search(keyring.User, name)
	require.NoError(t, err)
	require.Equal(t, key, found)
	test.RequireKeyQuota(t, destination.Link(key))
	require.Equal(t, []keyring.KeyID{key}, test.NativeKeyringLinks(t, destination))
	require.NoError(t, source.Unlink(key))
	require.Empty(t, test.NativeKeyringLinks(t, source))
	missing, err := source.Search(keyring.User, name)
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Zero(t, missing)
	stillLinked, err := destination.Search(keyring.User, name)
	require.NoError(t, err)
	require.Equal(t, key, stillLinked)
	payload, err := stillLinked.Read()
	require.NoError(t, err)
	require.Equal(t, []byte{1}, payload)

	require.NoError(t, destination.Unlink(key))
	require.Empty(t, test.NativeKeyringLinks(t, destination))
	_, err = session.Search(keyring.User, name)
	require.ErrorIs(t, err, test.ErrNoKey)
}

func TestPermissionAndOwnershipChanges(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	ring, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	key, err := ring.Add(keyring.User, "synthetic", []byte{1})
	test.RequireKeyQuota(t, err)
	permissions := keyring.Permissions{Owner: keyring.View | keyring.SetAttr, Group: keyring.Search, Other: keyring.View}
	require.NoError(t, key.SetPermissions(permissions))
	metadata, err := key.Describe()
	require.NoError(t, err)
	require.Equal(t, permissions, metadata.Permissions)

	require.ErrorIs(t, key.Update([]byte{2}), test.ErrPermissionDenied)
	payload, err := key.Read()
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Nil(t, payload)
	_, err = ring.Search(keyring.User, "synthetic")
	require.ErrorIs(t, err, test.ErrPermissionDenied)

	require.NoError(t, key.ChangeOwner(keyring.KeepID, metadata.GID))
	require.NoError(t, key.ChangeOwner(metadata.UID, keyring.KeepID))
	current, err := key.Describe()
	require.NoError(t, err)
	require.Equal(t, metadata, current)
	require.NoError(t, key.SetPermissions(keyring.Permissions{Owner: keyring.View}))
	require.ErrorIs(t, key.ChangeOwner(metadata.UID, metadata.GID), test.ErrPermissionDenied)
	current, err = key.Describe()
	require.NoError(t, err)
	require.Equal(t, metadata.UID, current.UID)
	require.Equal(t, metadata.GID, current.GID)
}

func TestRevokeAndInvalidateAffectEveryLink(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	ring, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	second, err := ring.New("second")
	test.RequireKeyQuota(t, err)
	revoked, err := ring.Add(keyring.User, "revoked", []byte{1})
	test.RequireKeyQuota(t, err)
	invalidate, err := ring.Add(keyring.User, "invalidated", []byte{2})
	test.RequireKeyQuota(t, err)
	// Keep direct read rights so key state determines the read error even
	// after the session stops conferring possession.
	permissions := keyring.Permissions{Possessor: keyring.AllRights, Owner: keyring.Read}
	require.NoError(t, revoked.SetPermissions(permissions))
	require.NoError(t, invalidate.SetPermissions(permissions))
	test.RequireKeyQuota(t, second.Link(revoked))
	test.RequireKeyQuota(t, second.Link(invalidate))

	require.NoError(t, revoked.Revoke())
	payload, err := revoked.Read()
	require.True(t, errors.Is(err, test.ErrKeyRevoked) || errors.Is(err, test.ErrNoKey), "revoked read: %v", err)
	require.Nil(t, payload)
	found, err := second.Search(keyring.User, "revoked")
	require.True(t, errors.Is(err, test.ErrKeyRevoked) || errors.Is(err, test.ErrNoKey), "revoked search: %v", err)
	require.Zero(t, found)

	require.NoError(t, invalidate.Invalidate())
	payload, err = invalidate.Read()
	require.ErrorIs(t, err, test.ErrNoKey)
	require.Nil(t, payload)
	found, err = second.Search(keyring.User, "invalidated")
	require.True(t, errors.Is(err, test.ErrKeyRevoked) || errors.Is(err, test.ErrNoKey), "invalidated search: %v", err)
	require.Zero(t, found)
}

func TestReadDuringUpdatesReturnsWholePayloads(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}

	ring, err := keyring.NewSession()
	test.RequireKeyQuota(t, err)
	short, long := []byte{2}, bytes.Repeat([]byte{7}, 2048)
	key, err := ring.Add(keyring.User, "synthetic", short)
	test.RequireKeyQuota(t, err)
	require.NoError(t, key.SetPermissions(keyring.Permissions{Owner: keyring.AllRights}))

	start := make(chan struct{})
	finished := make(chan error, 1)
	go updatePayloads(key, short, long, start, finished)
	close(start)
	for range 32 {
		payload, err := key.Read()
		require.NoError(t, err)
		require.True(t, bytes.Equal(payload, short) || bytes.Equal(payload, long), "unexpected snapshot length %d", len(payload))
	}
	test.RequireKeyQuota(t, test.Receive(t, finished))
}

func updatePayloads(key keyring.KeyID, short, long []byte, start <-chan struct{}, finished chan<- error) {
	<-start
	for range 32 {
		if err := key.Update(long); err != nil {
			finished <- err
			return
		}
		if err := key.Update(short); err != nil {
			finished <- err
			return
		}
	}
	finished <- nil
}

func TestRejectsInvalidIDsAndOptions(t *testing.T) {
	const key keyring.KeyID = 0
	const ring keyring.RingID = 0
	_, err := key.Describe()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = key.Read()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, key.Update([]byte{1}), os.ErrInvalid)
	require.ErrorIs(t, key.Revoke(), os.ErrInvalid)
	require.ErrorIs(t, key.Invalidate(), os.ErrInvalid)
	require.ErrorIs(t, key.ChangeOwner(0, 0), os.ErrInvalid)
	require.ErrorIs(t, keyring.KeyID(1).SetPermissions(keyring.Permissions{Other: 0xff}), os.ErrInvalid)
	require.ErrorIs(t, ring.Link(1), os.ErrInvalid)
	require.ErrorIs(t, ring.Unlink(1), os.ErrInvalid)
	_, err = keyring.Scope(0).Current()
	require.ErrorIs(t, err, os.ErrInvalid)
	for _, selector := range []keyring.KernelRing{0, 1, keyring.KernelRing(keyring.Session)} {
		id, err := selector.Resolve()
		require.ErrorIs(t, err, os.ErrInvalid)
		require.Zero(t, id)
	}
	_, err = keyring.Scope(keyring.BPF).Ensure()
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = ring.New("nested")
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = keyring.RingID(1).Add(keyring.Ring, "nested", nil)
	require.ErrorIs(t, err, os.ErrInvalid)
	_, err = keyring.RingID(1).Search(keyring.User, "name\x00other")
	require.ErrorIs(t, err, os.ErrInvalid)
}
