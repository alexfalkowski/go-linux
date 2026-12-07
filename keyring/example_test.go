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
// The worker reads the payload, removes its link, and prints its length.
//
//	3
func ExampleNewSession() {
	runtime.LockOSThread()
	session, err := keyring.NewSession()
	if err != nil {
		panic(err)
	}
	key, err := session.Add(keyring.User, "worker-token", []byte{1, 2, 3})
	if err != nil {
		panic(err)
	}
	payload, err := key.Read()
	if err != nil {
		panic(err)
	}
	if err := session.Unlink(key); err != nil {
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
