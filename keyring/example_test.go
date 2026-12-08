//go:build linux

package keyring_test

import (
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/keyring"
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
	// The example reports errors by panicking. Only its two allocations
	// depend on key quota; read and unlink failures must fail the test.
	defer func() {
		if cause := recover(); cause != nil {
			call, ok := cause.(*os.SyscallError)
			if !ok || (call.Syscall != "keyctl join session keyring" && call.Syscall != "add_key") {
				panic(cause)
			}
			test.RequireKeyQuota(t, call)
		}
	}()
	require.Equal(t, "3\n", test.ExampleOutput(t, ExampleNewSession))
}
