//go:build linux && cgo

package userfaultfd_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/faultaccess"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestContinueMapsShmemWithProtectionAndDeferredWake(t *testing.T) {
	const features = userfaultfd.MinorShmem | userfaultfd.WriteProtectShmemHugetlb
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	file, region := test.FaultFileMapping(t, page)
	_, err := file.WriteAt([]byte("cp"), 0)
	require.NoError(t, err)
	handler := test.FaultHandler(t, features)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Minor|userfaultfd.WriteProtect)
	require.NoError(t, err)

	data := region.Bytes()
	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[0], 'w') })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Same(t, registration, event.Registration)
	require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultMinor, event.Flags)

	mapped, err := registration.Continue(event.PageOffset, page, userfaultfd.ResolveWriteProtected|userfaultfd.DontWake)
	require.NoError(t, err)
	require.Equal(t, page, mapped)
	pending := test.StartRead(t, handler.ReadEvent)

	require.NoError(t, registration.Wake(event.PageOffset, page))
	fault := test.Receive(t, pending)
	require.NoError(t, fault.Err)
	require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultWriteProtected, fault.Value.Flags)

	require.NoError(t, registration.ClearWriteProtection(fault.Value.PageOffset, page, 0))
	require.NoError(t, test.Receive(t, write))
	var contents [2]byte
	_, err = file.ReadAt(contents[:], 0)
	require.NoError(t, err)
	require.Equal(t, "wp", string(contents[:]))
}

func TestUnregisterReleasesMinorFault(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.MinorShmem) {
		return
	}
	page := os.Getpagesize()
	file, region := test.FaultFileMapping(t, page)
	_, err := file.WriteAt([]byte{'c'}, 0)
	require.NoError(t, err)
	handler := test.FaultHandler(t, userfaultfd.MinorShmem)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Minor)
	require.NoError(t, err)

	data := region.Bytes()
	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[0], 'w') })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.FaultWrite|userfaultfd.FaultMinor, event.Flags)

	require.NoError(t, registration.Unregister())
	require.NoError(t, test.Receive(t, write))
	require.Equal(t, byte('w'), data[0])
}

func TestContinueReportsPartialProgress(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.MinorShmem) {
		return
	}
	page := os.Getpagesize()
	file, region := test.FaultFileMapping(t, 2*page)
	source := bytes.Repeat([]byte{'c'}, 2*page)
	_, err := file.WriteAt(source, 0)
	require.NoError(t, err)
	handler := test.FaultHandler(t, userfaultfd.MinorShmem)
	registration, err := handler.RegisterWithModes(region, 0, 2*page, userfaultfd.Minor)
	require.NoError(t, err)
	_, err = registration.Continue(page, page, 0)
	require.NoError(t, err)

	mapped, err := registration.Continue(0, 2*page, 0)
	require.ErrorIs(t, err, test.ErrTryAgain)
	require.Equal(t, page, mapped)
	require.NoError(t, registration.Unregister())
	require.Equal(t, source, region.Bytes())
}

func TestContinueRejectsAbsentBackingPage(t *testing.T) {
	if !test.UserfaultFDProcess(t, userfaultfd.MinorShmem) {
		return
	}
	page := os.Getpagesize()
	_, region := test.FaultFileMapping(t, page)
	handler := test.FaultHandler(t, userfaultfd.MinorShmem)
	registration, err := handler.RegisterWithModes(region, 0, page, userfaultfd.Minor)
	require.NoError(t, err)

	mapped, err := registration.Continue(0, page, 0)
	require.ErrorIs(t, err, test.ErrBadAddress)
	require.Zero(t, mapped)
}
