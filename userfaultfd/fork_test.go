//go:build linux && cgo

package userfaultfd_test

import (
	"bytes"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/mmap"
	"github.com/alexfalkowski/go-linux/v2/userfaultfd"
	"github.com/stretchr/testify/require"
)

func TestForkNotificationResolvesChildFaultAtIndependentAddressSpace(t *testing.T) {
	if !test.UserfaultFDForkProcess(t) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	parent := test.FaultHandler(t, userfaultfd.ForkEvents|userfaultfd.ExactAddress|userfaultfd.ThreadID)
	registration, err := parent.Register(region, 0, page)
	require.NoError(t, err)
	before := test.FaultDescriptors(t)

	const offset = 17
	worker := test.StartForkFaultRead(t, &region.Bytes()[offset])
	_, err = parent.ReadEvent()
	require.ErrorIs(t, err, test.ErrNotSupported)
	fork, err := parent.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Fork, fork.Kind)
	require.NotNil(t, fork.Child)
	child := fork.Child
	test.Cleanup(t, child)
	require.NoError(t, child.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.Len(t, test.FaultDescriptors(t), len(before)+1)

	event, err := child.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.PageFault, event.Kind)
	address := uint64(test.MappingAddress(region.Bytes()))
	require.Equal(t, address, event.Fault.PageAddress)
	require.Equal(t, address+offset, event.Fault.Address)
	require.NotZero(t, event.Fault.ThreadID)

	source := bytes.Repeat([]byte{42}, page)
	copied, err := child.Copy(event.Fault.PageAddress, source, 0)
	require.NoError(t, err)
	require.Equal(t, page, copied)
	require.Equal(t, byte(42), worker.Read(t))
	require.NoError(t, child.Close())
	require.Equal(t, before, test.FaultDescriptors(t))

	zeroed, err := registration.Zero(0, page, 0)
	require.NoError(t, err)
	require.Equal(t, page, zeroed)
	require.Zero(t, region.Bytes()[offset], "child population did not populate the parent")
}

func TestClosingParentLeavesChildResolutionAvailable(t *testing.T) {
	if !test.UserfaultFDForkProcess(t) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	parent := test.FaultHandler(t, userfaultfd.ForkEvents)
	registration, err := parent.Register(region, 0, page)
	require.NoError(t, err)
	worker := test.StartForkFaultRead(t, &region.Bytes()[0])
	fork, err := parent.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Fork, fork.Kind)
	require.NotNil(t, fork.Child)
	child := fork.Child
	test.Cleanup(t, child)
	require.NoError(t, child.SetReadDeadline(time.Now().Add(5*time.Second)))

	require.NoError(t, parent.Close())
	require.ErrorIs(t, registration.Unregister(), os.ErrClosed)
	event, err := child.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.PageFault, event.Kind)
	zeroed, err := child.Zero(event.Fault.PageAddress, page, 0)
	require.NoError(t, err)
	require.Equal(t, page, zeroed)
	require.Zero(t, worker.Read(t))
}

func TestClosedChildRejectsReadDeadline(t *testing.T) {
	if !test.UserfaultFDForkProcess(t) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	parent := test.FaultHandler(t, userfaultfd.ForkEvents)
	_, err := parent.Register(region, 0, page)
	require.NoError(t, err)
	worker := test.StartForkFaultRead(t, &region.Bytes()[0])
	fork, err := parent.ReadNotification()
	require.NoError(t, err)
	require.Equal(t, userfaultfd.Fork, fork.Kind)
	child := fork.Child
	require.NotNil(t, child)

	require.NoError(t, child.Close())
	require.ErrorIs(t, child.SetReadDeadline(time.Time{}), os.ErrClosed)

	worker.Read(t)
}

func TestForkAdoptionFailureClosesChildDescriptor(t *testing.T) {
	if !test.UserfaultFDForkProcess(t) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	parent := test.FaultHandler(t, userfaultfd.ForkEvents)
	_, err := parent.Register(region, 0, page)
	require.NoError(t, err)
	worker := test.StartForkFaultRead(t, &region.Bytes()[0])
	test.RequireFaultNotificationReady(t)
	before := test.FaultDescriptors(t)

	test.LockThread()
	test.RefuseFaultPoll(t)
	event, err := parent.ReadNotification()
	require.ErrorIs(t, err, os.ErrNoDeadline)
	require.Zero(t, event)
	require.Equal(t, before, test.FaultDescriptors(t))
	require.Zero(t, worker.Read(t), "closing the unadopted descriptor released the child")
}

// Read and populate a missing page in a forked checkpoint worker.
//
//	checkpoint page supplied
func ExampleChildHandler_Copy() {
	// The fixture has registered a private mapping and started a native fork.
	fork, err := forkExampleParent.ReadNotification()
	if err != nil {
		panic(err)
	}
	if fork.Kind != userfaultfd.Fork {
		panic("expected a fork event")
	}
	child := fork.Child
	defer child.Close()
	if err := child.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		panic(err)
	}

	event, err := child.ReadNotification()
	if err != nil {
		panic(err)
	}
	if event.Kind != userfaultfd.PageFault {
		panic("expected a page fault")
	}
	page := make([]byte, os.Getpagesize())
	copy(page, "checkpoint page")
	if _, err := child.Copy(event.Fault.PageAddress, page, 0); err != nil {
		panic(err)
	}
	fmt.Println("checkpoint page supplied")
}

func TestExampleChildCopy(t *testing.T) {
	if !test.UserfaultFDForkProcess(t) {
		return
	}

	page := os.Getpagesize()
	region := test.Anonymous(t, page, mmap.Options{Protection: mmap.Read | mmap.Write})
	parent := test.FaultHandler(t, userfaultfd.ForkEvents)
	_, err := parent.Register(region, 0, page)
	require.NoError(t, err)
	worker := test.StartForkFaultRead(t, &region.Bytes()[0])
	forkExampleParent = parent

	output := test.ExampleOutput(t, ExampleChildHandler_Copy)
	require.Contains(t, output, "checkpoint page supplied")
	require.Equal(t, byte('c'), worker.Read(t))
}

var forkExampleParent *userfaultfd.Handler
