//go:build linux

package keyring_test

import (
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/alexfalkowski/go-linux/v7/keyring"
)

// Linux invokes the test binary as /sbin/request-key only on the disposable VM.
func TestMain(m *testing.M) {
	if os.Args[0] != "/sbin/request-key" {
		os.Exit(m.Run())
	}
	runtime.LockOSThread()
	if len(os.Args) != 8 || os.Args[1] != "create" {
		os.Exit(2)
	}
	serial, err := strconv.ParseInt(os.Args[2], 10, 32)
	if err != nil || serial <= 0 {
		os.Exit(2)
	}
	if err := completeRequest(keyring.KeyID(serial)); err != nil {
		os.Exit(1)
	}
}

func completeRequest(key keyring.KeyID) error {
	callout, err := requestCallout(key)
	if err != nil {
		return err
	}

	switch callout {
	case "":
		err = key.Instantiate([]byte("empty callout"), keyring.CompleteWithoutLink)
	case "instantiate":
		err = key.Instantiate([]byte("fixture credential"), keyring.CompleteToRequestor)
	case "release":
		err = releaseAndInstantiate(key)
	case "reject":
		return key.Reject(test.ErrPermissionDenied, 3*time.Second, keyring.CompleteToRequestor)
	case "negate":
		return key.Negate(3*time.Second, keyring.CompleteWithoutLink)
	default:
		return errors.New("unknown fixture callout")
	}
	// Report exhausted quota to the requestor while we still hold authority.
	if errors.Is(err, test.ErrQuotaExceeded) {
		return key.Reject(test.ErrQuotaExceeded, 3*time.Second, keyring.CompleteWithoutLink)
	}
	return err
}

func requestCallout(key keyring.KeyID) (string, error) {
	token, err := key.AssumeAuthority()
	if err != nil {
		return "", err
	}

	description, err := key.Describe()
	if err != nil {
		return "", err
	}
	if description.Type != keyring.User || !strings.HasPrefix(description.Name, "go-linux-keyring-fixture-") {
		return "", errors.New("request outside the fixture")
	}

	callout, err := token.Read()
	if err != nil {
		return "", err
	}

	return string(callout), nil
}

func releaseAndInstantiate(key keyring.KeyID) error {
	if err := keyring.ReleaseAuthority(); err != nil {
		return err
	}

	err := key.Instantiate([]byte("authority still active"), keyring.CompleteWithoutLink)
	if !errors.Is(err, test.ErrOperationNotPermitted) {
		return errors.New("completion after release must report EPERM")
	}

	token, err := key.AssumeAuthority()
	if err != nil {
		return err
	}

	err = key.Instantiate([]byte("wrong destination"), keyring.CompletionDestination(token))
	if !errors.Is(err, test.ErrPermissionDenied) {
		return errors.New("completion to an unwritable destination must report EACCES")
	}

	ring, err := keyring.Thread.Ensure()
	if err != nil {
		return err
	}

	return key.Instantiate([]byte("authority restored"), keyring.CompletionDestination(ring))
}
