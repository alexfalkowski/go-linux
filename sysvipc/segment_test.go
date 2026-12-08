//go:build linux

package sysvipc_test

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"runtime/debug"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/capability"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/sysvipc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSegmentIdentityAndMetadata(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.IPCUmask(t, 0o777)
	const key sysvipc.Key = -915
	size := os.Getpagesize() + 1
	segment := newSegment(t, key, size)
	duplicate, err := sysvipc.NewSegment(key, size+1, 0o600)
	require.ErrorIs(t, err, test.ErrExists)
	require.Nil(t, duplicate)
	require.Equal(t, []int32{int32(segment.ID())}, test.SystemVSegmentIDs(t))

	opened, err := sysvipc.OpenSegment(key)
	require.NoError(t, err)
	require.Equal(t, segment.ID(), opened.ID())
	stat, err := opened.Stat()
	require.NoError(t, err)
	require.Equal(t, key, stat.Key)
	require.EqualValues(t, size, stat.Size)
	require.Zero(t, stat.Attachments)
	require.Zero(t, stat.Flags)
	require.Equal(t, fs.FileMode(0o600), stat.Settings.Permissions, "creation ignores umask")
	require.EqualValues(t, os.Geteuid(), stat.CreatorUID)
	require.EqualValues(t, os.Getegid(), stat.CreatorGID)
	require.Equal(t, stat.CreatorUID, stat.Settings.OwnerUID)
	require.Equal(t, stat.CreatorGID, stat.Settings.OwnerGID)
	require.EqualValues(t, os.Getpid(), stat.CreatorPID)
	require.Zero(t, stat.LastPID)
	require.True(t, stat.LastAttach.IsZero())
	require.True(t, stat.LastDetach.IsZero())
	require.WithinDuration(t, time.Now(), stat.LastChange, 5*time.Second)

	invalid := stat.Settings
	invalid.Permissions = fs.ModeSetuid
	require.ErrorIs(t, segment.Set(invalid), os.ErrInvalid)
	unchanged, err := segment.Stat()
	require.NoError(t, err)
	require.Equal(t, stat, unchanged)

	require.NoError(t, opened.Remove())
	require.Empty(t, test.SystemVSegmentIDs(t))
	missing, err := sysvipc.OpenSegment(key)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Nil(t, missing)
}

func TestSegmentSharesBytesAcrossProcessesAfterRemovalMark(t *testing.T) {
	const role = "segment-worker"
	if id, peer := test.IPCPeerID(t, role); peer {
		rewriteSharedByte(t, sysvipc.SegmentID(id))
		return
	}
	if !test.IPCNamespace(t) {
		return
	}

	const key sysvipc.Key = 915
	size := os.Getpagesize() + 1
	segment := newSegment(t, key, size)
	attachment := attachSegment(t, segment, sysvipc.ReadWrite)
	view := attachment.Bytes()
	require.Len(t, view, size)
	require.Equal(t, size, cap(view))
	require.Equal(t, make([]byte, size), view)
	view[size-1] = 'a'

	require.NoError(t, segment.Remove())
	_, err := sysvipc.OpenSegment(key)
	require.ErrorIs(t, err, test.ErrNotExist)
	require.Equal(t, []int32{int32(segment.ID())}, test.SystemVSegmentIDs(t))
	marked, err := segment.Stat()
	require.NoError(t, err)
	require.Equal(t, sysvipc.SegmentMarkedForRemoval, marked.Flags)
	require.Equal(t, sysvipc.Private, marked.Key)
	require.EqualValues(t, 1, marked.Attachments)

	worker, input := test.StartIPCPeer(t, role, int32(segment.ID()))
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		stat, err := segment.Stat()
		require.NoError(collect, err)
		require.EqualValues(collect, 2, stat.Attachments)
		require.EqualValues(collect, worker.Process.Pid, stat.LastPID)
	}, 5*time.Second, time.Millisecond)
	require.NoError(t, input.Close())
	require.NoError(t, worker.Wait())
	require.Equal(t, byte('b'), view[size-1])

	remaining, err := segment.Stat()
	require.NoError(t, err)
	require.EqualValues(t, 1, remaining.Attachments)
	require.EqualValues(t, worker.Process.Pid, remaining.LastPID)
	require.WithinDuration(t, time.Now(), remaining.LastDetach, 5*time.Second)
	require.NoError(t, attachment.Close())
	require.Empty(t, test.SystemVSegmentIDs(t))
	missing, err := segment.Attach(sysvipc.ReadOnly)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.Nil(t, missing)
}

func rewriteSharedByte(t *testing.T, id sysvipc.SegmentID) {
	t.Helper()
	segment, err := sysvipc.SegmentFromID(id)
	require.NoError(t, err)
	attachment, err := segment.Attach(sysvipc.ReadWrite)
	require.NoError(t, err)
	view := attachment.Bytes()
	require.Equal(t, byte('a'), view[len(view)-1])
	view[len(view)-1] = 'b'
	_, err = io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
	// Process exit releases the worker's attachment.
}

func TestSegmentReadOnlyAttachmentEnforcesPermissions(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	test.LockThread()
	require.NoError(t, capability.SetCurrent(capability.Sets{}))
	segment := newSegment(t, sysvipc.Private, 1)
	writable := attachSegment(t, segment, sysvipc.ReadWrite)
	writable.Bytes()[0] = 's'

	stat, err := segment.Stat()
	require.NoError(t, err)
	settings := stat.Settings
	settings.Permissions = 0o400
	require.NoError(t, segment.Set(settings))
	updated, err := segment.Stat()
	require.NoError(t, err)
	require.Equal(t, settings, updated.Settings)
	denied, err := segment.Attach(sysvipc.ReadWrite)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Nil(t, denied)

	reader := attachSegment(t, segment, sysvipc.ReadOnly)
	view := reader.Bytes()
	require.Equal(t, byte('s'), view[0])

	requireSegmentFault(t, view, func() {
		view[0] = 'x'
	})
	require.Equal(t, byte('s'), writable.Bytes()[0])

	settings.Permissions = 0
	require.NoError(t, segment.Set(settings))
	_, err = segment.Stat()
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	denied, err = segment.Attach(sysvipc.ReadOnly)
	require.ErrorIs(t, err, test.ErrPermissionDenied)
	require.Nil(t, denied)

	writable.Bytes()[0] = 't'
	require.Equal(t, byte('t'), view[0], "permission changes apply to new attachments")
}

func TestSegmentDetachInvalidatesOnlyItsOwnView(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	segment := newSegment(t, sysvipc.Private, 1)
	writer := attachSegment(t, segment, sysvipc.ReadWrite)
	reader := attachSegment(t, segment, sysvipc.ReadOnly)
	view := writer.Bytes()
	view[0] = 42

	require.NoError(t, writer.Close())
	requireSegmentFault(t, view, func() {
		t.Logf("unexpectedly read %d", view[0])
	})
	require.Nil(t, writer.Bytes())
	require.ErrorIs(t, writer.Close(), os.ErrClosed)
	require.EqualValues(t, 42, reader.Bytes()[0])
	require.NoError(t, reader.Close())

	stat, err := segment.Stat()
	require.NoError(t, err)
	require.Zero(t, stat.Attachments)
	require.WithinDuration(t, time.Now(), stat.LastAttach, 5*time.Second)
	require.WithinDuration(t, time.Now(), stat.LastDetach, 5*time.Second)
	require.EqualValues(t, os.Getpid(), stat.LastPID)
	require.Equal(t, []int32{int32(segment.ID())}, test.SystemVSegmentIDs(t))
}

func TestSegmentAttachFailureDetachesMapping(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	segment := newSegment(t, sysvipc.Private, 1)
	before, err := segment.Stat()
	require.NoError(t, err)
	require.True(t, before.LastAttach.IsZero())
	require.True(t, before.LastDetach.IsZero())
	t.Run("deny segment control on the attaching thread", func(t *testing.T) {
		test.LockThread()
		test.RefuseSystemVSegmentControl(t)
		attachment, err := segment.Attach(sysvipc.ReadWrite)
		require.ErrorIs(t, err, test.ErrPermissionDenied)
		require.Nil(t, attachment)
	})

	after, err := segment.Stat()
	require.NoError(t, err)
	require.WithinDuration(t, time.Now(), after.LastAttach, 5*time.Second)
	require.WithinDuration(t, time.Now(), after.LastDetach, 5*time.Second)
	require.Zero(t, after.Attachments)
	require.NoError(t, segment.Remove())
	require.Empty(t, test.SystemVSegmentIDs(t))
}

func TestSegmentDetachFailureRetainsAttachmentForRetry(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	segment := newSegment(t, sysvipc.Private, 1)
	attachment := attachSegment(t, segment, sysvipc.ReadWrite)
	attachment.Bytes()[0] = 'a'
	t.Run("deny detach on the closing thread", func(t *testing.T) {
		test.LockThread()
		test.RefuseSystemVDetach(t)
		require.ErrorIs(t, attachment.Close(), test.ErrPermissionDenied)
	})

	require.Equal(t, []byte{'a'}, attachment.Bytes())
	stat, err := segment.Stat()
	require.NoError(t, err)
	require.EqualValues(t, 1, stat.Attachments)
	require.NoError(t, attachment.Close())
	require.NoError(t, segment.Remove())
	require.Empty(t, test.SystemVSegmentIDs(t))
}

func TestSegmentConcurrentCloseDetachesOnce(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	segment := newSegment(t, sysvipc.Private, 1)
	attachment := attachSegment(t, segment, sysvipc.ReadWrite)
	require.NoError(t, segment.Remove())

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- attachment.Close()
		}()
	}
	close(start)

	first := test.Receive(t, results)
	second := test.Receive(t, results)
	require.ElementsMatch(t, []error{nil, os.ErrClosed}, []error{first, second})
	require.Nil(t, attachment.Bytes())
	require.Empty(t, test.SystemVSegmentIDs(t))
}

func TestSegmentRejectsInvalidArgumentsWithoutCreatingObjects(t *testing.T) {
	if !test.IPCNamespace(t) {
		return
	}

	const key sysvipc.Key = 916
	segment, err := sysvipc.NewSegment(key, 0, 0o600)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, segment)
	segment, err = sysvipc.NewSegment(key, -1, 0o600)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, segment)
	segment, err = sysvipc.NewSegment(key, 1, fs.ModeSetuid)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, segment)
	require.Empty(t, test.SystemVSegmentIDs(t))

	segment, err = sysvipc.OpenSegment(sysvipc.Private)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, segment)
	missing, err := sysvipc.SegmentFromID(math.MaxInt32)
	require.NoError(t, err, "creating an address does not acquire a segment")
	attachment, err := missing.Attach(sysvipc.ReadOnly)
	require.ErrorIs(t, err, test.ErrInvalidArgument)
	require.Nil(t, attachment)

	segment = newSegment(t, key, 1)
	attachment, err = segment.Attach(sysvipc.AttachmentMode(2))
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, attachment)
	stat, err := segment.Stat()
	require.NoError(t, err)
	require.True(t, stat.LastAttach.IsZero())
}

func TestZeroSegmentAndAttachmentOwnNothing(t *testing.T) {
	var segment sysvipc.Segment
	require.EqualValues(t, -1, segment.ID())
	_, err := segment.Stat()
	require.ErrorIs(t, err, os.ErrInvalid)
	require.ErrorIs(t, segment.Set(sysvipc.SegmentSettings{}), os.ErrInvalid)
	require.ErrorIs(t, segment.Remove(), os.ErrInvalid)
	attachment, err := segment.Attach(sysvipc.ReadWrite)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, attachment)

	var absent *sysvipc.Segment
	require.EqualValues(t, -1, absent.ID())
	address, err := sysvipc.SegmentFromID(-1)
	require.ErrorIs(t, err, os.ErrInvalid)
	require.Nil(t, address)
	address, err = sysvipc.SegmentFromID(0)
	require.NoError(t, err)
	require.Zero(t, address.ID())

	var zero sysvipc.Attachment
	require.Nil(t, zero.Bytes())
	require.ErrorIs(t, zero.Close(), os.ErrInvalid)
}

func newSegment(t *testing.T, key sysvipc.Key, size int) *sysvipc.Segment {
	t.Helper()
	segment, err := sysvipc.NewSegment(key, size, 0o600)
	require.NoError(t, err)
	t.Cleanup(func() {
		err := segment.Remove()
		if !errors.Is(err, test.ErrInvalidArgument) {
			require.NoError(t, err)
		}
	})
	return segment
}

func attachSegment(t *testing.T, segment *sysvipc.Segment, mode sysvipc.AttachmentMode) *sysvipc.Attachment {
	t.Helper()
	attachment, err := segment.Attach(mode)
	require.NoError(t, err)
	test.Cleanup(t, attachment)
	return attachment
}

// requireSegmentFault runs only in bounded IPC test children.
func requireSegmentFault(t *testing.T, view []byte, access func()) {
	t.Helper()
	address := test.MappingAddress(view)
	previous := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(previous)
	defer func() {
		fault, ok := recover().(interface {
			error
			Addr() uintptr
		})
		require.True(t, ok, "access must fault at the shared address")
		require.Equal(t, address, fault.Addr())
	}()

	access()
}
