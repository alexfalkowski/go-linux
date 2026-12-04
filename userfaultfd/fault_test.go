//go:build linux && cgo

package userfaultfd_test

import (
	"bytes"
	"os"
	"runtime"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/faultaccess"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestCopyResolvesFaultWithRegistrationIdentity(t *testing.T) {
	const features = userfaultfd.ThreadID | userfaultfd.ExactAddress
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, 3*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, features)
	available := handler.Capabilities()
	require.Equal(t, userfaultfd.ThreadID|userfaultfd.ExactAddress, available.Features&(userfaultfd.ThreadID|userfaultfd.ExactAddress))
	require.Equal(t, userfaultfd.OpRegister|userfaultfd.OpUnregister, available.Operations&(userfaultfd.OpRegister|userfaultfd.OpUnregister))
	_, err := handler.Register(region, 0, page)
	require.NoError(t, err)
	registration, err := handler.Register(region, page, 2*page)
	require.NoError(t, err)

	const byteOffset = 17
	data := region.Bytes()
	threadID := make(chan int, 1)
	read := test.StartFault(t, handler, func() byte {
		threadID <- test.LockThread()
		return faultaccess.ReadByte(&data[2*page+byteOffset])
	})
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Same(t, registration, event.Registration)
	require.Equal(t, page+byteOffset, event.Offset)
	require.Equal(t, page, event.PageOffset)
	require.EqualValues(t, test.Receive(t, threadID), event.ThreadID)
	require.Zero(t, event.Flags&userfaultfd.FaultWrite)

	source := bytes.Repeat([]byte{42}, page)
	copied, err := registration.Copy(event.PageOffset, source, 0)
	require.NoError(t, err)
	require.Equal(t, page, copied)
	require.Equal(t, byte(42), test.Receive(t, read))
	require.Equal(t, source, data[2*page:])
}

func TestZeroWithDeferredWakeResumesWriter(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	data := region.Bytes()
	write := test.StartFault(t, handler, func() error { return faultaccess.WriteByte(&data[17], 'x') })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Same(t, registration, event.Registration)
	require.Zero(t, event.Offset)
	require.Zero(t, event.ThreadID)
	require.NotZero(t, event.Flags&userfaultfd.FaultWrite)

	zeroed, err := registration.Zero(event.PageOffset, page, userfaultfd.DontWake)
	require.NoError(t, err)
	require.Equal(t, page, zeroed)
	test.Pending(t, write)

	require.NoError(t, registration.Wake(event.PageOffset, page))
	require.NoError(t, test.Receive(t, write))
	require.Zero(t, data[18])
	require.Equal(t, byte('x'), data[17])
}

func TestClosingHandlerReleasesFaultWithoutUnmapping(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	data := region.Bytes()
	read := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
	_, err = handler.ReadEvent()
	require.NoError(t, err)

	require.NoError(t, handler.Close())
	require.Zero(t, test.Receive(t, read))
	require.ErrorIs(t, registration.Unregister(), os.ErrClosed)
	data[0] = 7
	require.Equal(t, byte(7), region.Bytes()[0])
}

func TestFaultingProcessCanExitWithPendingFault(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	data := region.Bytes()
	_ = test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
	event, err := handler.ReadEvent()
	require.NoError(t, err)
	require.Same(t, registration, event.Registration)

	// Exit without running cleanup to exercise kernel teardown of a pending fault.
	os.Exit(0)
}

func TestUnregisterReleasesFaultAndRetiresToken(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	data := region.Bytes()
	read := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
	event, err := handler.ReadEvent()
	require.NoError(t, err)

	require.NoError(t, registration.Unregister())
	require.Zero(t, test.Receive(t, read))
	replacement, err := handler.Register(region, 0, page)
	require.NoError(t, err)
	require.NotSame(t, replacement, event.Registration)
	_, err = event.Registration.Zero(event.PageOffset, page, 0)
	require.ErrorIs(t, err, os.ErrClosed)
	require.ErrorIs(t, registration.Unregister(), os.ErrClosed)
}

func TestCopyRejectsRegisteredSourceAndAllowsRecovery(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, 2*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, 2*page)
	require.NoError(t, err)

	data := region.Bytes()
	read := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
	event, err := handler.ReadEvent()
	require.NoError(t, err)

	copied, err := registration.Copy(event.PageOffset, data[page:], 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Zero(t, copied)

	_, err = registration.Zero(event.PageOffset, page, 0)
	require.NoError(t, err)
	require.Zero(t, test.Receive(t, read))
}

func TestResolverCanCollectWhileWorkerIsFaulted(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	runtime.GOMAXPROCS(1)
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	data := region.Bytes()
	read := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
	event, err := handler.ReadEvent()
	require.NoError(t, err)

	runtime.GC()
	copied, err := registration.Copy(event.PageOffset, bytes.Repeat([]byte{'g'}, page), 0)
	require.NoError(t, err)
	require.Equal(t, page, copied)
	require.Equal(t, byte('g'), test.Receive(t, read))
}
