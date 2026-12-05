//go:build linux && cgo

package userfaultfd_test

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/test/faultaccess"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestFaultReadRacingWithMappingClosePreservesIdentity(t *testing.T) {
	if !test.UserfaultFDProcess(t, 0) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	handler := test.FaultHandler(t, 0)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	data := region.Bytes()
	worker := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
	test.RequireFaultNotificationReady(t)

	var group sync.WaitGroup
	var event userfaultfd.Event
	var readErr error
	group.Go(func() { event, readErr = handler.ReadEvent() })

	_, err = registration.Zero(0, page, 0)
	require.NoError(t, err)
	require.Zero(t, test.Receive(t, worker))
	require.NoError(t, region.Close())
	require.NoError(t, handler.SetReadDeadline(time.Now()))
	group.Wait()

	if readErr != nil {
		require.ErrorIs(t, readErr, os.ErrDeadlineExceeded, "resolution can wake the worker before the fault is read")
	} else {
		require.Same(t, registration, event.Registration)
	}
}

func TestCopyFromReusedAddressCanRetryAfterUnmap(t *testing.T) {
	const features = userfaultfd.UnmapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	options := mmap.Options{Protection: mmap.Read | mmap.Write}
	target := test.Anonymous(t, page, options)
	retiring := test.Anonymous(t, page, options)
	former := &retiring.Bytes()[0]
	handler := test.FaultHandler(t, features)
	destination, err := handler.Register(target, 0, page)
	require.NoError(t, err)
	_, err = handler.Register(retiring, 0, page)
	require.NoError(t, err)

	closing := test.Start(t, retiring.Close)
	test.RequireFaultNotificationReady(t)
	source := test.MapVacatedPage(t, former)
	source[0] = 42

	copied, err := destination.Copy(0, source, 0)
	require.ErrorIs(t, err, test.ErrTryAgain)
	require.Zero(t, copied)

	event, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Unmap, event.Kind)
	require.NoError(t, test.Receive(t, closing))

	copied, err = destination.Copy(0, source, 0)
	require.NoError(t, err)
	require.Equal(t, page, copied)
	require.Equal(t, byte(42), target.Bytes()[0])
}

func TestRemapRetainsRegistrationAtDestination(t *testing.T) {
	const features = userfaultfd.RemapEvents | userfaultfd.UnmapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	pageBytes := uint64(page) //nolint:gosec // The system page size is positive.
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	old := test.BlockMappingGrowth(t, region.Bytes())
	handler := test.FaultHandler(t, features)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	resize := test.Start(t, func() error { return region.Resize(2 * page) })
	remap, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Remap, remap.Kind)
	unmap, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Unmap, unmap.Kind)
	require.Equal(t, userfaultfd.MappingEvent{Start: uint64(old), Length: pageBytes}, unmap.Mapping)
	require.NoError(t, test.Receive(t, resize))

	data := region.Bytes()
	destination := test.MappingAddress(data)
	require.NotEqual(t, old, destination)
	require.Equal(t, userfaultfd.MappingEvent{Start: uint64(old), Length: pageBytes, Destination: uint64(destination)}, remap.Mapping)

	read := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[page]) })
	fault, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.PageFault, fault.Kind)
	require.Same(t, registration, fault.Fault.Registration)
	require.Equal(t, page, fault.Fault.PageOffset, "the grown page inherits the registration")

	source := make([]byte, page)
	source[0] = 42
	copied, err := registration.Copy(fault.Fault.PageOffset, source, 0)
	require.NoError(t, err)
	require.Equal(t, page, copied)
	require.Equal(t, byte(42), test.Receive(t, read))
}

func TestUnregisterDuringRemapReleasesDestination(t *testing.T) {
	const features = userfaultfd.RemapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	old := test.BlockMappingGrowth(t, region.Bytes())
	handler := test.FaultHandler(t, features)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	resize := test.Start(t, func() error { return region.Resize(2 * page) })
	test.RequireFaultNotificationReady(t)
	unregister := test.Start(t, registration.Unregister)
	event, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Remap, event.Kind)
	require.NoError(t, test.Receive(t, resize))
	require.NoError(t, test.Receive(t, unregister))

	data := region.Bytes()
	require.NotEqual(t, old, test.MappingAddress(data))
	require.Zero(t, data[0], "the moved page can be used after unregister")
	require.Zero(t, data[page], "unregister also releases the inherited tail")
}

func TestRelocationWithoutRemapEventsRetiresRegistration(t *testing.T) {
	const features = userfaultfd.UnmapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, 2*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	// Free the trailing page for the guard that forces relocation.
	require.NoError(t, region.Resize(page))
	old := test.BlockMappingGrowth(t, region.Bytes())

	// Fault in the source so Linux keeps it separate from the destination
	// and reports the source unmap even when the two ranges are adjacent.
	region.Bytes()[0] = 42
	handler := test.FaultHandler(t, features)
	registration, err := handler.Register(region, 0, page)
	require.NoError(t, err)

	resize := test.Start(t, func() error { return region.Resize(2 * page) })
	event, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Unmap, event.Kind)
	require.Equal(t, uint64(old), event.Mapping.Start)
	require.NoError(t, test.Receive(t, resize))

	require.ErrorIs(t, registration.Unregister(), os.ErrClosed)
	require.NoError(t, region.Advise(mmap.DontNeed))
	data := region.Bytes()
	require.NotEqual(t, old, test.MappingAddress(data))
	require.Zero(t, data[0], "the destination follows ordinary mapping rules")
}

func TestRegistrationCanChangeBetweenDiscardNotifications(t *testing.T) {
	const features = userfaultfd.RemoveEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	region := test.Anonymous(t, 3*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	base := uint64(test.MappingAddress(region.Bytes()))
	handler := test.FaultHandler(t, features)
	first, err := handler.Register(region, 0, page)
	require.NoError(t, err)
	_, err = handler.Register(region, 2*page, page)
	require.NoError(t, err)

	discard := test.Start(t, func() error { return region.Advise(mmap.DontNeed) })
	event, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Remove, event.Kind)
	require.Equal(t, base, event.Mapping.Start)
	test.RequireFaultNotificationReady(t)
	closing := test.Start(t, region.Close)

	_, err = handler.Register(region, page, page)
	require.NoError(t, err)
	require.NoError(t, first.Unregister())

	event, err = handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Remove, event.Kind)
	require.Equal(t, base+uint64(2*page), event.Mapping.Start) //nolint:gosec // The system page size is positive.
	require.NoError(t, test.Receive(t, discard))
	require.NoError(t, test.Receive(t, closing))
}

func TestRemoveDiscardsPagesAndPreservesRegistration(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		features userfaultfd.Features
		advice   mmap.Advice
	}{
		{name: "anonymous", features: userfaultfd.RemoveEvents, advice: mmap.DontNeed},
		{name: "shmem", features: userfaultfd.RemoveEvents | userfaultfd.MissingShmem, advice: mmap.Remove},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if !test.UserfaultFDProcess(t, scenario.features) {
				return
			}
			page := os.Getpagesize()
			pageBytes := uint64(page) //nolint:gosec // The system page size is positive.
			var region *mmap.Region
			if scenario.advice == mmap.Remove {
				_, region = test.FaultFileMapping(t, page)
			} else {
				region = test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
			}
			data := region.Bytes()
			data[0] = 42
			handler := test.FaultHandler(t, scenario.features)
			registration, err := handler.Register(region, 0, page)
			require.NoError(t, err)

			discard := test.Start(t, func() error { return region.Advise(scenario.advice) })
			remove, err := handler.ReadNotification()
			require.NoError(t, err)
			require.Equal(t, userfaultfd.Remove, remove.Kind)
			require.Equal(t, userfaultfd.MappingEvent{Start: uint64(test.MappingAddress(data)), Length: pageBytes}, remove.Mapping)
			require.NoError(t, test.Receive(t, discard))

			read := test.StartFault(t, handler, func() byte { return faultaccess.ReadByte(&data[0]) })
			fault, err := handler.ReadNotification()
			require.NoError(t, err)
			require.Equal(t, userfaultfd.PageFault, fault.Kind)
			require.Same(t, registration, fault.Fault.Registration)
			source := make([]byte, page)
			source[0] = 7
			copied, err := registration.Copy(fault.Fault.PageOffset, source, 0)
			require.NoError(t, err)
			require.Equal(t, page, copied)
			require.Equal(t, byte(7), test.Receive(t, read))
		})
	}
}

func TestUnmapClipsSurvivingRegistrationAndRetiresRemovedRange(t *testing.T) {
	const features = userfaultfd.UnmapEvents
	if !test.UserfaultFDProcess(t, features) {
		return
	}
	page := os.Getpagesize()
	pageBytes := uint64(page) //nolint:gosec // The system page size is positive.
	region := test.Anonymous(t, 3*page, mmap.Options{Protection: mmap.Read | mmap.Write})
	base := uint64(test.MappingAddress(region.Bytes()))
	handler := test.FaultHandler(t, features)
	retained, err := handler.Register(region, 0, 2*page)
	require.NoError(t, err)
	removed, err := handler.Register(region, 2*page, page)
	require.NoError(t, err)

	resize := test.Start(t, func() error { return region.Resize(page) })
	shrink, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Unmap, shrink.Kind)
	require.Equal(t, userfaultfd.MappingEvent{Start: base + pageBytes, Length: 2 * pageBytes}, shrink.Mapping)
	require.NoError(t, test.Receive(t, resize))

	require.ErrorIs(t, removed.Unregister(), os.ErrClosed)
	_, err = retained.Zero(page, page, 0)
	require.ErrorIs(t, err, os.ErrInvalid)
	zeroed, err := retained.Zero(0, page, 0)
	require.NoError(t, err)
	require.Equal(t, page, zeroed)

	closeMapping := test.Start(t, region.Close)
	unmap, err := handler.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Unmap, unmap.Kind)
	require.Equal(t, userfaultfd.MappingEvent{Start: base, Length: pageBytes}, unmap.Mapping)
	require.NoError(t, test.Receive(t, closeMapping))
	require.ErrorIs(t, retained.Unregister(), os.ErrClosed)
}
