//go:build linux && cgo

package userfaultfd_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/faultaccess"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestClearingWriteProtectionCanDeferWake(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.WriteProtectFaults) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, 2*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	data := region.Bytes()
	data[page] = 'a'
	handler := test.FaultHandler(t, userfaultfd.WriteProtectFaults)
	registration, err := handler.RegisterWithModes(region, 0, 2*page, userfaultfd.WriteProtect)
	require.NoError(t, err)
	require.NoError(t, registration.WriteProtect(page, page))

	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[page], 'b') })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Same(t, registration, event.Registration)
	require.Equal(t, page, event.PageOffset)
	require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultWriteProtected, event.Flags)
	require.Equal(t, byte('a'), data[page])

	require.NoError(t, registration.ClearWriteProtection(event.PageOffset, page, userfaultfd.DontWake))
	test.Pending(t, write)

	require.NoError(t, registration.Wake(event.PageOffset, page))
	require.NoError(t, test.Receive(t, write))
	require.Equal(t, byte('b'), data[page])
}

func TestUnregisterReleasesWriteProtectionFault(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.WriteProtectFaults) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	data := region.Bytes()
	data[0] = 'a'
	handler := test.FaultHandler(t, userfaultfd.WriteProtectFaults)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.WriteProtect)
	require.NoError(t, err)
	require.NoError(t, registration.WriteProtect(0, page))

	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[0], 'w') })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultWriteProtected, event.Flags)

	require.NoError(t, registration.Unregister())
	require.NoError(t, test.Receive(t, write))
	require.Equal(t, byte('w'), data[0])
}

func TestUnregisterWakeDenialClosesHandler(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.WriteProtectFaults) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, 2*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	data := region.Bytes()
	data[0] = 'a'
	handler := test.FaultHandler(t, userfaultfd.WriteProtectFaults)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.WriteProtect)
	require.NoError(t, err)
	other, err := handler.Register(region, page, page)
	require.NoError(t, err)
	require.NoError(t, registration.WriteProtect(0, page))
	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[0], 'w') })

	test.LockThread()
	test.RefuseFaultWake(t)
	err = registration.Unregister()
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	var call *os.SyscallError
	require.ErrorAs(t, err, &call)
	require.Equal(t, "UFFDIO_WAKE", call.Syscall)

	require.NoError(t, test.Receive(t, write))
	require.ErrorIs(t, registration.Unregister(), os.ErrClosed)
	require.ErrorIs(t, other.Unregister(), os.ErrClosed)
	_, err = handler.ReadEvent()
	require.ErrorIs(t, err, os.ErrClosed)
	_, err = handler.Register(region, 0, page)
	require.ErrorIs(t, err, os.ErrClosed)
}

func TestUnpopulatedPrivatePageStaysWritableByDefault(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.WriteProtectFaults) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, userfaultfd.WriteProtectFaults)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.WriteProtect)
	require.NoError(t, err)
	require.NoError(t, registration.WriteProtect(0, page))

	data := region.Bytes()
	require.NoError(t, faultaccess.WriteByte(&data[0], 'w'))
	require.Equal(t, byte('w'), data[0])
}

func TestWriteProtectionFaultsOnUnpopulatedPages(t *testing.T) {
	page := os.Getpagesize()
	for _, scenario := range []struct {
		name     string
		mode     mmap.Mode
		features userfaultfd.Features
	}{
		{name: "explicitly protected private anonymous", mode: mmap.Private, features: userfaultfd.WriteProtectUnpopulated},
		{name: "default shmem", mode: mmap.Shared, features: userfaultfd.WriteProtectShmemHugetlb},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			features := userfaultfd.WriteProtectFaults | scenario.features
			if !test.UserfaultFDProcess(t, features) {
				return
			}
			region := test.Anonymous(t, page, mmap.Options{Mode: scenario.mode, Protection: mmap.Read | mmap.Write})
			handler := test.FaultHandler(t, features)
			registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.WriteProtect)
			require.NoError(t, err)
			require.NoError(t, registration.WriteProtect(0, page))

			data := region.Bytes()
			write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[0], 'w') })
			event, err := handler.ReadEvent()
			require.NoError(t, err)
			require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultWriteProtected, event.Flags)

			require.NoError(t, registration.ClearWriteProtection(event.PageOffset, page, 0))
			require.NoError(t, test.Receive(t, write))
			require.Equal(t, byte('w'), data[0])
		})
	}
}

func TestCopyResolvesMissingFaultAndKeepsWriteProtection(t *testing.T) {
	const features = userfaultfd.WriteProtectFaults | userfaultfd.WriteProtectUnpopulated
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, features)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Missing|userfaultfd.WriteProtect)
	require.NoError(t, err)
	require.NoError(t, registration.WriteProtect(0, page))
	source := bytes.Repeat([]byte{'s'}, page)

	data := region.Bytes()
	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[0], 'n') })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.FaultWrite, event.Flags, "anonymous missing fault precedes the write-protect fault")

	copied, err := registration.Copy(event.PageOffset, source, userfaultfd.ResolveWriteProtected)
	require.NoError(t, err)
	require.Equal(t, page, copied)

	event, err = handler.ReadEvent()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultWriteProtected, event.Flags)
	require.Equal(t, source, data)

	require.NoError(t, registration.Unregister())
	require.NoError(t, test.Receive(t, write))
	require.Equal(t, byte('n'), data[0])
	require.ErrorIs(t, registration.ClearWriteProtection(event.PageOffset, page, 0), os.ErrClosed)
}
