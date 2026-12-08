//go:build linux

package mount

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// StatMask identifies statmount fields to request or fields supplied by Linux.
type StatMask uint64

// MaskSuperblock requests device identity, magic, and superblock flags.
const MaskSuperblock StatMask = 1 << 0

// MaskMount requests mount identity, parentage, attributes, and propagation.
const MaskMount StatMask = 1 << 1

// MaskPropagateFrom requests the dominating propagation peer group.
const MaskPropagateFrom StatMask = 1 << 2

// MaskRoot requests the path of the mount root within its filesystem.
const MaskRoot StatMask = 1 << 3

// MaskMountPoint requests the mount point relative to the selected root.
const MaskMountPoint StatMask = 1 << 4

// MaskFilesystemType requests the filesystem type.
const MaskFilesystemType StatMask = 1 << 5

// MaskNamespaceID requests the mount namespace's unique ID.
const MaskNamespaceID StatMask = 1 << 6

// MaskMountOptions requests the escaped, comma-separated mount options.
const MaskMountOptions StatMask = 1 << 7

// MaskFilesystemSubtype requests the filesystem subtype, where applicable.
const MaskFilesystemSubtype StatMask = 1 << 8

// MaskSource requests the mount's source string.
const MaskSource StatMask = 1 << 9

// MaskFilesystemOptions requests the individual filesystem options.
const MaskFilesystemOptions StatMask = 1 << 10

// MaskSecurityOptions requests the individual security options.
const MaskSecurityOptions StatMask = 1 << 11

// MaskSupported requests the statmount field mask supported by the kernel.
const MaskSupported StatMask = 1 << 12

// MaskUIDMappings requests the mount's UID mappings as seen by the caller.
const MaskUIDMappings StatMask = 1 << 13

// MaskGIDMappings requests the mount's GID mappings as seen by the caller.
const MaskGIDMappings StatMask = 1 << 14

const knownStatMask = MaskSuperblock | MaskMount | MaskPropagateFrom | MaskRoot |
	MaskMountPoint | MaskFilesystemType | MaskNamespaceID | MaskMountOptions |
	MaskFilesystemSubtype | MaskSource | MaskFilesystemOptions | MaskSecurityOptions |
	MaskSupported | MaskUIDMappings | MaskGIDMappings

// Propagation is the kernel's mount propagation mask. Unknown bits are retained.
type Propagation uint64

// Shared indicates that mount events propagate among peers.
const Shared Propagation = unix.MS_SHARED

// Slave indicates that the mount receives events from another peer group.
const Slave Propagation = unix.MS_SLAVE

// Private indicates that the mount does not propagate or receive mount events.
const Private Propagation = unix.MS_PRIVATE

// Unbindable indicates a private mount that cannot be bind-mounted.
const Unbindable Propagation = unix.MS_UNBINDABLE

// StatOptions selects which namespace and fields Stat queries.
type StatOptions struct {
	// Namespace selects the namespace to inspect.
	Namespace NamespaceSelector

	// Mask requests fields. Zero requests MaskMount. Unknown bits are invalid.
	Mask StatMask
}

// Info is a statmount observation. Read fields only when Mask reports their
// group. Mask, Supported, Attributes, and Propagation retain unknown bits.
// Info holds no kernel reference and can outlive the observed mount.
type Info struct {
	// Root is the path of the mount root within the filesystem (MaskRoot).
	Root string

	// MountPoint is the path relative to the root used by the kernel
	// (MaskMountPoint). It may be unavailable outside the caller's root.
	MountPoint string

	// FilesystemType is the kernel's filesystem name (MaskFilesystemType).
	FilesystemType string

	// FilesystemSubtype is reported where the filesystem defines a subtype
	// (MaskFilesystemSubtype).
	FilesystemSubtype string

	// Source is the filesystem-defined source string (MaskSource).
	Source string

	// MountOptions is the kernel's escaped options string (MaskMountOptions).
	MountOptions string

	// FilesystemOptions contains unescaped options (MaskFilesystemOptions).
	FilesystemOptions []string

	// SecurityOptions contains unescaped options (MaskSecurityOptions).
	SecurityOptions []string

	// UIDMappings contains kernel mapping lines (MaskUIDMappings). A present
	// mask bit with no entries means no mapping is visible to the caller.
	UIDMappings []string

	// GIDMappings contains kernel mapping lines (MaskGIDMappings). A present
	// mask bit with no entries means no mapping is visible to the caller.
	GIDMappings []string

	// Mask reports the fields supplied in this result.
	Mask StatMask

	// Supported reports the field bits recognized by the kernel (MaskSupported).
	Supported StatMask

	// ID identifies the mount for its system lifetime (MaskMount).
	ID ID

	// ParentID is the unique ID of the parent (MaskMount). For a mount that
	// is its own parent this equals ID.
	ParentID ID

	// NamespaceID identifies the mount namespace (MaskNamespaceID).
	NamespaceID NamespaceID

	// Attributes contains the full Linux MOUNT_ATTR_* value (MaskMount).
	Attributes uint64

	// Propagation describes how mount events travel (MaskMount).
	Propagation Propagation

	// PeerGroup identifies the shared peer group, if any (MaskMount).
	PeerGroup uint64

	// MasterGroup identifies the peer group this mount receives events from
	// (MaskMount).
	MasterGroup uint64

	// PropagateFrom identifies the nearest dominating peer group under the
	// caller's root, if any (MaskPropagateFrom).
	PropagateFrom uint64

	// SuperblockMagic is the filesystem magic (MaskSuperblock).
	SuperblockMagic uint64

	// DeviceMajor is the superblock device's major number (MaskSuperblock).
	DeviceMajor uint32

	// DeviceMinor is the superblock device's minor number (MaskSuperblock).
	DeviceMinor uint32

	// SuperblockFlags contains kernel superblock flags (MaskSuperblock).
	SuperblockFlags uint32

	// LegacyID is the reusable ID found in procfs mountinfo (MaskMount).
	LegacyID uint32

	// LegacyParentID is the reusable ID of the parent (MaskMount).
	LegacyParentID uint32
}

// Stat looks up a mount by its unique ID without acquiring a handle. A mount
// that disappears between List and Stat can return ENOENT. Invalid arguments
// match os.ErrInvalid. Variable results are bounded to 1 MiB, with EOVERFLOW
// if a result does not fit. Kernel permissions and other errno are preserved.
func Stat(id ID, options StatOptions) (Info, error) {
	const op = "statmount"

	if !validMountID(id) || options.Mask & ^knownStatMask != 0 {
		return Info{}, os.NewSyscallError(op, os.ErrInvalid)
	}

	var info Info
	err := options.Namespace.withRequest(op, id, statMask(options.Mask), func(request *mountIDRequest) error {
		var err error
		info, err = statMount(request, 0)
		return err
	})
	if err != nil {
		return Info{}, err
	}
	return info, nil
}

// StatFile observes the mount containing file (STATMOUNT_BY_FD). It borrows
// the file during the call and leaves its offset and ownership unchanged. A
// file can keep an unmounted mount alive, in which case the mount point and
// namespace ID may be unavailable. Mask and errors follow Stat. Nil files
// match os.ErrInvalid and closed files match os.ErrClosed.
func StatFile(file *os.File, mask StatMask) (Info, error) {
	const op = "statmount"

	if file == nil || mask & ^knownStatMask != 0 {
		return Info{}, os.NewSyscallError(op, os.ErrInvalid)
	}

	const statByFD = 1
	var info Info
	err := fileControl(file, op, "mount", func(fd int) error {
		request := mountIDRequest{
			size:  unix.MNT_ID_REQ_SIZE_VER1,
			fd:    uint32(fd), //nolint:gosec // Linux descriptors are nonnegative C int values.
			param: statMask(mask),
		}
		var err error
		info, err = statMount(&request, statByFD)
		return err
	})
	if err != nil {
		return Info{}, err
	}
	return info, nil
}

// Info observes the mount referenced by h. Linux 7.0 can return ENOENT for a
// freshly detached mount that has never been attached. Mask, lifetime, and
// errors follow StatFile.
func (h *Handle) Info(mask StatMask) (Info, error) {
	return StatFile(h.file, mask)
}

func statMask(mask StatMask) uint64 {
	if mask == 0 {
		return uint64(MaskMount)
	}

	return uint64(mask)
}

func statMount(request *mountIDRequest, flags uintptr) (Info, error) {
	const maxSize = 1 << 20

	for size := 1024; ; size *= 2 {
		buffer := make([]byte, size)
		_, _, errno := unix.Syscall6(unix.SYS_STATMOUNT, uintptr(unsafe.Pointer(request)),
			uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), flags, 0, 0)
		if errno == unix.EOVERFLOW && size < maxSize {
			continue
		}
		if errno != 0 {
			return Info{}, errno
		}

		return decodeInfo(buffer)
	}
}
