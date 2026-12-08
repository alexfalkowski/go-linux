//go:build linux && cgo

package test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/test/faultaccess"
	"github.com/alexfalkowski/go-linux/v7/userfaultfd"
)

// StartFaultRead starts a native byte read and joins it during test cleanup.
func StartFaultRead(t *testing.T, handler *userfaultfd.Handler, address *byte) <-chan byte {
	t.Helper()
	return StartFault(t, handler, func() byte {
		return faultaccess.ReadByte(address)
	})
}

// StartFaultWrite starts a native byte write and joins it during test cleanup.
func StartFaultWrite(t *testing.T, handler *userfaultfd.Handler, address *byte, value byte) <-chan error {
	t.Helper()
	return StartFault(t, handler, func() error {
		return faultaccess.WriteByte(address, value)
	})
}
