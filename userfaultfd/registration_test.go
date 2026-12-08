//go:build linux

package userfaultfd_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestRegistrationRejectsInvalidRanges(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)

	for _, scenario := range []struct {
		name           string
		offset, length int
	}{
		{name: "negative offset", offset: -page, length: page},
		{name: "unaligned offset", offset: 1, length: page},
		{name: "unaligned length", length: page - 1},
		{name: "empty range"},
		{name: "outside mapping", offset: page, length: page},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			registration, err := handler.Register(region, scenario.offset, scenario.length)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, registration)
		})
	}
}

func TestRegistrationRejectsOverlap(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, 3*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	_, err := handler.Register(region, page, 2*page)
	require.NoError(t, err)

	overlap, err := handler.Register(region, 0, 2*page)
	require.ErrorIs(t, err, test.ErrBusy)
	require.Nil(t, overlap)
}

func TestRegistrationRejectsInvalidModes(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)

	for _, scenario := range []struct {
		name  string
		modes userfaultfd.RegistrationModes
	}{
		{name: "empty"},
		{name: "unknown bit with valid mode", modes: userfaultfd.Missing | 1<<63},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			registration, err := handler.RegisterWithModes(region, 0, page, scenario.modes)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, registration)
		})
	}
}

func TestPrivateAnonymousRegistrationRejectsMinorMode(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.MinorShmem) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, userfaultfd.MinorShmem)

	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Missing|userfaultfd.Minor)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.Nil(t, registration)

	_, err = handler.Register(region, 0, page)
	require.NoError(t, err, "a refused mode leaves the mapping available for a later registration")
}

func TestMissingRegistrationRejectsWriteProtection(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.WriteProtectFaults) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, userfaultfd.WriteProtectFaults)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	require.ErrorIs(t, registration.WriteProtect(0, page), test.ErrNotSupported)
	copied, err := registration.Copy(0, make([]byte, page), userfaultfd.ResolveWriteProtected)
	require.ErrorIs(t, err, test.ErrNotSupported)
	require.Zero(t, copied)
}

func TestZeroRejectsWriteProtectedPopulation(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.WriteProtectFaults) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, userfaultfd.WriteProtectFaults)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Missing|userfaultfd.WriteProtect)
	require.NoError(t, err)

	zeroed, err := registration.Zero(0, page, userfaultfd.ResolveWriteProtected)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, zeroed)
}

func TestUnregisterWaitsForPendingCopy(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	source := bytes.Repeat([]byte{42}, page)
	resumeCopy := test.PauseAtIoctl(t, func() error {
		_, err := registration.Copy(0, source, 0)
		return err
	})
	unregistered := test.Start(t, registration.Unregister)

	require.NoError(t, resumeCopy())
	require.NoError(t, test.Receive(t, unregistered))
	require.Equal(t, source, region.Bytes())
}

func TestCopyReportsPartialProgress(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, 2*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, 2*page)
	require.NoError(t, err)
	_, err = registration.Zero(page, page, 0)
	require.NoError(t, err)

	source := bytes.Repeat([]byte{5}, 2*page)
	copied, err := registration.Copy(0, source, 0)
	require.ErrorIs(t, err, test.ErrTryAgain)
	require.Equal(t, page, copied)
	require.Equal(t, source[:page], region.Bytes()[:page])
	require.Equal(t, make([]byte, page), region.Bytes()[page:])
}
