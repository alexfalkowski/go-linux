//go:build linux

package sysvipc

import (
	"io/fs"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"
)

// SegmentID is a shared memory segment identifier in one IPC namespace. Zero
// can identify a live segment. A negative value is invalid.
type SegmentID int32

// SegmentSettings contains the fields replaced together by [Segment.Set].
type SegmentSettings struct {
	// OwnerUID is the owner's UID in the caller's user namespace.
	// Stat reports the overflow UID for an unmapped owner.
	OwnerUID uint32
	// OwnerGID is the owner's GID in the caller's user namespace.
	// Stat reports the overflow GID for an unmapped group.
	OwnerGID uint32
	// Permissions holds the low nine mode bits. Linux ignores the execute bits.
	Permissions fs.FileMode
}

// SegmentFlags contains kernel status bits from a segment's mode above the
// permission bits. Stat also preserves status bits unknown to this package.
type SegmentFlags uint32

// SegmentMarkedForRemoval indicates that Linux destroys the segment at the last detach.
const SegmentMarkedForRemoval SegmentFlags = 0o1000 // SHM_DEST

// SegmentLocked indicates that the segment was locked against swapping.
const SegmentLocked SegmentFlags = 0o2000 // SHM_LOCKED

// SegmentStat describes one kernel snapshot. Times have whole-second resolution.
type SegmentStat struct {
	// LastAttach records the last attach time. It is zero before the first attach.
	LastAttach time.Time
	// LastDetach records the last detach time. It is zero before the first detach.
	LastDetach time.Time
	// LastChange records creation or the most recent settings change.
	LastChange time.Time
	// Settings contains the current ownership and permission bits.
	Settings SegmentSettings
	// Size is the segment's exact byte length, before page rounding.
	Size uint64
	// Attachments counts current attachments, including separate attaches in the same process.
	Attachments uint64
	// Key is the lookup key, or Private if the segment has no lookup key.
	Key Key
	// Flags reports status bits such as SegmentMarkedForRemoval.
	Flags SegmentFlags
	// CreatorUID is the creator's UID in the caller's user namespace, or the overflow UID if unmapped.
	CreatorUID uint32
	// CreatorGID is the creator's GID in the caller's user namespace, or the overflow GID if unmapped.
	CreatorGID uint32
	// CreatorPID is the creator's process ID, or zero if outside the caller's PID namespace.
	CreatorPID int32
	// LastPID is the last attaching or detaching process ID, or zero before use or if outside the caller's PID namespace.
	LastPID int32
}

// NewSegment creates a zero-initialized shared memory segment of the given
// positive byte size. Linux enforces namespace size and capacity limits.
// A nonzero key is created exclusively and fails with EEXIST if already in
// use. Use Private for a fresh ID without a lookup key. Permissions must
// contain only the nine permission bits. Linux applies them independently
// of umask. The caller is responsible for Remove after success.
func NewSegment(key Key, size int, permissions fs.FileMode) (*Segment, error) {
	invalidSize := size <= 0
	invalidPermissions := permissions != permissions.Perm()
	if invalidSize || invalidPermissions {
		return nil, os.ErrInvalid
	}

	return getSegment(key, size, ipcCreate|ipcExclusive|int(permissions))
}

// OpenSegment looks up an existing segment by its nonzero key. Each subsequent
// operation checks access independently.
func OpenSegment(key Key) (*Segment, error) {
	if key == Private {
		return nil, os.ErrInvalid
	}

	return getSegment(key, 0, 0)
}

// SegmentFromID makes a segment address from a nonnegative ID received from a
// peer. It performs no syscall. Use it only with an ID from the same IPC
// namespace. Subsequent operations check the ID and access in that namespace.
func SegmentFromID(id SegmentID) (*Segment, error) {
	if id < 0 {
		return nil, os.ErrInvalid
	}

	return &Segment{id: id, valid: true}, nil
}

// Segment addresses a System V shared memory segment by ID in the calling
// thread's IPC namespace. Its methods can be called concurrently. The address
// holds no kernel reference. The owner calls Remove and each caller closes
// its own attachments. Operations on a zero or nil Segment return os.ErrInvalid.
type Segment struct {
	id    SegmentID
	valid bool
}

// ID returns the segment's numeric address, or -1 for a zero or nil Segment.
// It continues to return that address after removal and does not check liveness.
func (s *Segment) ID() SegmentID {
	if s == nil || !s.valid {
		return -1
	}
	return s.id
}

// Attach maps the segment at a kernel-chosen address and returns a newly owned
// attachment. Both modes require read access, and ReadWrite also requires write
// access. Linux allows a segment marked for removal to be attached by ID while
// an attachment still keeps it alive. A failed call returns no attachment.
func (s *Segment) Attach(mode AttachmentMode) (*Attachment, error) {
	id := s.ID()
	if id < 0 {
		return nil, os.ErrInvalid
	}

	var flags int
	switch mode {
	case ReadWrite:
	case ReadOnly:
		flags = unix.SHM_RDONLY
	default:
		return nil, os.ErrInvalid
	}

	// The binding attaches and then reads the size in the same IPC namespace.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	data, err := unix.SysvShmAttach(int(id), 0, flags)
	if err != nil {
		return nil, err
	}

	return &Attachment{data: data}, nil
}

// Stat reads the segment's size, ownership, permissions, flags, and activity.
// The kernel requires read access.
func (s *Segment) Stat() (SegmentStat, error) {
	var descriptor unix.SysvShmDesc
	err := s.control(ipcStat, &descriptor)
	if err != nil {
		return SegmentStat{}, err
	}

	const permissionsMask = 0o777
	stat := SegmentStat{
		Size:        descriptor.Segsz,
		Attachments: descriptor.Nattch,
		Key:         Key(descriptor.Perm.Key),
		Flags:       SegmentFlags(descriptor.Perm.Mode &^ permissionsMask),
		CreatorUID:  descriptor.Perm.Cuid,
		CreatorGID:  descriptor.Perm.Cgid,
		CreatorPID:  descriptor.Cpid,
		LastPID:     descriptor.Lpid,
		LastAttach:  ipcTime(descriptor.Atime),
		LastDetach:  ipcTime(descriptor.Dtime),
		LastChange:  time.Unix(descriptor.Ctime, 0),
		Settings: SegmentSettings{
			OwnerUID:    descriptor.Perm.Uid,
			OwnerGID:    descriptor.Perm.Gid,
			Permissions: fs.FileMode(descriptor.Perm.Mode).Perm(),
		},
	}
	return stat, nil
}

// Set replaces the owner UID, owner GID, and permission bits in one operation.
// All fields are applied, including zeros. The owner, creator, or an
// appropriately privileged caller can set them. To preserve ownership, both
// owner IDs must be mapped in the caller's user namespace.
func (s *Segment) Set(settings SegmentSettings) error {
	if settings.Permissions != settings.Permissions.Perm() {
		return os.ErrInvalid
	}

	descriptor := unix.SysvShmDesc{
		Perm: unix.SysvIpcPerm{Uid: settings.OwnerUID, Gid: settings.OwnerGID, Mode: uint32(settings.Permissions)},
	}
	return s.control(ipcSet, &descriptor)
}

// Remove releases the lookup key and marks the segment for destruction when
// its last attachment closes. An unattached segment is destroyed immediately.
// Existing attachments and their views stay valid. The owner, creator, or an
// appropriately privileged caller can remove it.
func (s *Segment) Remove() error {
	return s.control(ipcRemove, nil)
}

func (s *Segment) control(command int, descriptor *unix.SysvShmDesc) error {
	id := s.ID()
	if id < 0 {
		return os.ErrInvalid
	}

	_, err := unix.SysvShmCtl(int(id), command, descriptor)
	return err
}

func getSegment(key Key, size, flags int) (*Segment, error) {
	id, err := unix.SysvShmGet(int(key), size, flags)
	if err != nil {
		return nil, err
	}

	return &Segment{id: SegmentID(id), valid: true}, nil //nolint:gosec // shmget returns a nonnegative kernel int.
}
