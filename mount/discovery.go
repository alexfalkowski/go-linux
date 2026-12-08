//go:build linux

package mount

import (
	"os"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v2/internal/nsfd"
	"github.com/alexfalkowski/go-linux/v2/namespace"
	"golang.org/x/sys/unix"
)

// List uses listmount to return up to the requested number of mount IDs. Use
// the last ID as After for the next call with the same namespace, parent, and
// order. An empty page ends traversal. A traversal is not an atomic snapshot;
// mount changes can affect which IDs appear and whether Stat can find them.
// Argument errors match os.ErrInvalid. Kernel errors preserve errno identity.
func List(options ListOptions) ([]ID, error) {
	const op = "listmount"

	if options.invalid() {
		return nil, os.NewSyscallError(op, os.ErrInvalid)
	}

	parent := options.Parent
	if parent == 0 {
		parent = rootMountID
	}

	limit := options.Limit
	if limit == 0 {
		limit = 128
	}
	var flags uintptr
	if options.Order == DecreasingID {
		flags = listMountReverse
	}

	ids := make([]ID, limit)
	var count uintptr
	err := options.Namespace.withRequest(op, parent, uint64(options.After), func(request *mountIDRequest) error {
		result, _, errno := unix.Syscall6(unix.SYS_LISTMOUNT, uintptr(unsafe.Pointer(request)),
			uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)), flags, 0, 0)
		if errno != 0 {
			return errno
		}

		count = result
		return nil
	})
	if err != nil {
		return nil, err
	}
	if count > uintptr(len(ids)) {
		return nil, os.NewSyscallError(op, unix.EPROTO)
	}
	return ids[:count:count], nil
}

// ID is a unique mount identity for the running system. It is distinct from
// the reusable ID found in procfs mountinfo. Use a List result or convert
// file.Metadata.MountID when its mask contains file.MaskUniqueMountID.
type ID uint64

// NamespaceID is the numeric identity reported by statmount. It is distinct
// from the inode number in a procfs namespace path.
type NamespaceID uint64

// NamespaceSelector selects the calling thread's mount namespace by default.
// Set either ID or Handle to select another namespace without entering it.
type NamespaceSelector struct {
	// Handle borrows a mount namespace reference for the duration of the call.
	Handle *namespace.Handle

	// ID selects a namespace by numeric identity and does not pin its lifetime.
	ID NamespaceID
}

func (selector NamespaceSelector) withRequest(op string, id ID, param uint64, operation func(*mountIDRequest) error) error {
	request := mountIDRequest{size: unix.MNT_ID_REQ_SIZE_VER1, id: id, param: param, namespaceID: selector.ID}
	if selector.Handle == nil {
		return os.NewSyscallError(op, operation(&request))
	}
	if selector.ID != 0 {
		return os.NewSyscallError(op, os.ErrInvalid)
	}

	file := (*nsfd.Handle)(selector.Handle).File()
	return fileControl(file, op, "namespace", func(fd int) error {
		// In the namespace selector, Linux treats fd 0 as unspecified.
		if fd == 0 {
			duplicate, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 1)
			if err != nil {
				return err
			}
			defer unix.Close(duplicate)
			fd = duplicate
		}
		request.fd = uint32(fd) //nolint:gosec // Linux descriptors are nonnegative C int values.
		return operation(&request)
	})
}

// ListOrder determines which mount IDs are returned first.
type ListOrder uint8

// IncreasingID lists the lowest IDs first and is the default.
const IncreasingID ListOrder = 0

// DecreasingID lists the highest IDs first (LISTMOUNT_REVERSE).
const DecreasingID ListOrder = 1

// ListOptions selects one bounded page of mount IDs from a namespace.
type ListOptions struct {
	// Namespace selects the namespace to inspect.
	Namespace NamespaceSelector

	// Parent selects descendants of this mount, excluding Parent itself.
	// Zero lists all mounts reachable from the kernel-selected root.
	Parent ID

	// After excludes this ID and starts past it in the selected Order. Zero
	// starts a new traversal. A cursor mount can disappear between calls.
	After ID

	// Limit bounds the page to at most this many IDs. Zero uses 128. The
	// maximum is 4096.
	Limit int

	// Order selects the direction of traversal.
	Order ListOrder
}

func (options ListOptions) invalid() bool {
	invalidParent := options.Parent != 0 && !validMountID(options.Parent)
	invalidCursor := options.After != 0 && !validMountID(options.After)
	invalidLimit := options.Limit < 0 || options.Limit > 4096
	return invalidParent || invalidCursor || invalidLimit || options.Order > DecreasingID
}

const (
	firstUniqueMountID = 1<<31 + 1
	rootMountID        = ^ID(0)
	listMountReverse   = 1
)

// mountIDRequest is the fixed-size Linux mnt_id_req (version 1). x/sys
// supplies the published size and syscall numbers.
type mountIDRequest struct {
	size        uint32
	fd          uint32
	id          ID
	param       uint64
	namespaceID NamespaceID
}

func validMountID(id ID) bool {
	return id >= firstUniqueMountID && id != rootMountID
}
