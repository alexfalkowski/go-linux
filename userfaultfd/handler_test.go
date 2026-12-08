//go:build linux

package userfaultfd_test

import (
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/capability"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestNewRejectsUnknownFeature(t *testing.T) {
	handler, err := userfaultfd.New(1 << 63)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, handler)
}

func TestZeroOwners(t *testing.T) {
	var (
		handler      userfaultfd.Handler
		child        userfaultfd.ChildHandler
		registration userfaultfd.Registration
	)

	_, err := handler.ReadEvent()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, handler.Close(), os.ErrInvalid)
	require.ErrorIs(t, registration.Unregister(), os.ErrInvalid)

	_, err = child.ReadNotification()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, child.Close(), os.ErrInvalid)
}

func TestForkNegotiationRefusedWithoutPtraceCapability(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	before := test.FaultDescriptors(t)

	handler, err := userfaultfd.New(userfaultfd.ForkEvents)
	require.ErrorIs(t, err, test.ErrOperationNotPermitted)
	require.ErrorContains(t, err, "UFFDIO_API")
	require.Nil(t, handler)
	require.Equal(t, before, test.FaultDescriptors(t))
}

func TestFaultOnlyReadLeavesMappingNotificationQueued(t *testing.T) {
	const features = userfaultfd.UnmapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, features)
	_, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	closing := test.Start(t, region.Close)
	_, err = handler.ReadEvent()
	require.ErrorIs(t, err, test.ErrNotSupported)

	event, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Unmap, event.Kind)
	require.NoError(t, test.Receive(t, closing))
}

func TestHandlerCloseReleasesPendingUnmapAndUnregister(t *testing.T) {
	const features = userfaultfd.UnmapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, features)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	closing := test.Start(t, region.Close)
	test.RequireFaultNotificationReady(t)
	unregister := test.Start(t, registration.Unregister)

	require.NoError(t, handler.Close())
	require.NoError(t, test.Receive(t, closing))
	require.ErrorIs(t, test.Receive(t, unregister), os.ErrClosed)
}

func TestNegotiationFailureClosesDescriptor(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	test.LockThread()
	test.RefuseFaultNegotiation(t)
	before := test.FaultDescriptors(t)

	handler, err := userfaultfd.New(userfaultfd.ThreadID)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.ErrorContains(t, err, "UFFDIO_API")
	require.Nil(t, handler)
	require.Equal(t, before, test.FaultDescriptors(t))
}

func TestReadDeadlineInterruptsPendingEventRead(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	handler := test.FaultHandler(t, 0)
	pending := test.StartRead(t, handler.ReadEvent)

	require.NoError(t, handler.SetReadDeadline(time.Now()))
	require.ErrorIs(t, test.Receive(t, pending).Err, os.ErrDeadlineExceeded)
}

func TestReadDeadlineExpiresWhileCopyIsPending(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	source := make([]byte, page)
	resumeCopy := test.PauseAtIoctl(t, func() error {
		_, err := registration.Copy(0, source, 0)
		return err
	})
	pending := test.StartRead(t, handler.ReadEvent)

	require.NoError(t, handler.SetReadDeadline(time.Now()))
	require.ErrorIs(t, test.Receive(t, pending).Err, os.ErrDeadlineExceeded)
	require.NoError(t, resumeCopy())
}

func TestCloseInterruptsPendingEventRead(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}

	handler := test.FaultHandler(t, 0)
	pending := test.StartRead(t, handler.ReadEvent)

	require.NoError(t, handler.Close())
	require.ErrorIs(t, test.Receive(t, pending).Err, os.ErrClosed)
	require.ErrorIs(t, handler.Close(), os.ErrClosed)
}
