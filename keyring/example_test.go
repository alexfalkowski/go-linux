//go:build linux

package keyring_test

import (
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/keyring"
	"github.com/stretchr/testify/require"
)

// In a dedicated worker, store synthetic bytes in a private session keyring.
// A matching thread or process key takes precedence. The worker checks
// the returned ID before reading the payload and printing its length.
//
//	3
func ExampleNewSession() {
	runtime.LockOSThread()
	session, err := keyring.NewSession()
	if err != nil {
		panic(err)
	}
	const description = "worker-token"
	added, err := session.Add(keyring.User, description, []byte{1, 2, 3})
	if err != nil {
		panic(err)
	}
	defer func() {
		if err := session.Unlink(added); err != nil {
			panic(err)
		}
	}()

	key, err := keyring.Request(keyring.User, description, 0)
	if err != nil {
		panic(err)
	}
	if key != added {
		panic("request returned a different key")
	}
	payload, err := key.Read()
	if err != nil {
		panic(err)
	}
	fmt.Println(len(payload))
}

func TestExampleNewSession(t *testing.T) {
	if !test.KeyringProcess(t) {
		return
	}
	defer requireExampleKeyQuota(t, "add_key")
	require.Equal(t, "3\n", test.ExampleOutput(t, ExampleNewSession))
}

// Request a synthetic worker key through a configured helper. The fixture
// publishes a credential in the worker's anonymous session ring.
//
//	fixture credential
func ExampleRequestWithCallout() {
	runtime.LockOSThread()
	session, err := keyring.NewSession()
	if err != nil {
		panic(err)
	}
	key, err := keyring.RequestWithCallout(keyring.User, "go-linux-keyring-fixture-worker", "instantiate", session)
	if err != nil {
		panic(err)
	}
	payload, err := key.Read()
	if err != nil {
		panic(err)
	}
	fmt.Println(string(payload))
}

func TestExampleRequestWithCallout(t *testing.T) {
	if !test.RequestKeyProcess(t) {
		return
	}
	defer requireExampleKeyQuota(t, "request_key")
	require.Equal(t, "fixture credential\n", test.ExampleOutput(t, ExampleRequestWithCallout))
}

// Both examples allocate a session ring and a key. Payload and cleanup failures
// must still fail the fixture even when verification is optional.
func requireExampleKeyQuota(t *testing.T, allocation string) {
	t.Helper()
	if cause := recover(); cause != nil {
		call, ok := cause.(*os.SyscallError)
		if !ok || (call.Syscall != "keyctl join session keyring" && call.Syscall != allocation) {
			panic(cause)
		}
		test.RequireKeyQuota(t, call)
	}
}
