//go:build linux

package userfaultfd

import (
	"encoding/binary"
	"math"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ChildNotification carries one record from a ChildHandler.
type ChildNotification struct {
	// Child is populated for Fork. The reader owns it and must close it.
	Child *ChildHandler
	// Fault is populated for PageFault.
	Fault ChildFault
	// Mapping is populated for Remap, Remove, or Unmap.
	Mapping MappingEvent
	// Kind selects the payload.
	Kind NotificationKind
}

// ChildFault describes an access in a forked address space. Treat addresses
// as values to pass to the reporting handler.
type ChildFault struct {
	// Flags reports the access and fault type, including unnamed kernel bits.
	Flags FaultFlags
	// Address is the virtual address in the child, page-aligned unless
	// ExactAddress was enabled.
	Address uint64
	// PageAddress rounds Address down to the system base-page size. Round down
	// to the backing huge-page size for hugetlb resolution.
	PageAddress uint64
	// ThreadID is the faulting Linux thread ID, or zero unless ThreadID was enabled.
	ThreadID uint32
}

func adoptChildHandler(record *[eventSize]byte) (*ChildHandler, error) {
	fd := binary.NativeEndian.Uint32(record[8:12])
	if fd > math.MaxInt32 {
		return nil, unix.EPROTO
	}

	// Linux installs the descriptor during read, carrying over O_NONBLOCK
	// and O_CLOEXEC from the original context.
	file, err := adoptFaultFile(uintptr(fd))
	if err != nil {
		return nil, err
	}

	return &ChildHandler{file: file}, nil
}

// ChildHandler owns the userfaultfd delivered for a forked address space.
// Resolution uses addresses reported by that handler. The kernel checks the
// child's registrations and backing. Methods are safe for concurrent use.
// Use one notification reader when processing order matters. Do not copy a
// ChildHandler after use. Its zero value owns nothing and returns os.ErrInvalid.
type ChildHandler struct {
	file *os.File
}

// ReadNotification consumes one record in kernel delivery order and waits for
// a record, a read deadline, or Close. A Fork record transfers ownership of
// another ChildHandler for the descendant. Reading a lifecycle event lets the
// corresponding syscall proceed. The child retains the parent's negotiated
// features, including any mapping events.
func (c *ChildHandler) ReadNotification() (ChildNotification, error) {
	if c.file == nil {
		return ChildNotification{}, os.ErrInvalid
	}

	var record [eventSize]byte
	n, err := c.file.Read(record[:])
	if err != nil {
		return ChildNotification{}, err
	}
	if n != len(record) {
		return ChildNotification{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: unix.EPROTO}
	}

	kind := NotificationKind(record[0])
	switch kind {
	case PageFault:
		address := binary.NativeEndian.Uint64(record[16:24])
		page := uint64(os.Getpagesize()) //nolint:gosec // The system page size is positive.
		fault := ChildFault{
			Flags:   FaultFlags(binary.NativeEndian.Uint64(record[8:16])),
			Address: address, PageAddress: address - address%page,
			ThreadID: binary.NativeEndian.Uint32(record[24:28]),
		}
		return ChildNotification{Kind: kind, Fault: fault}, nil
	case Fork:
		child, err := adoptChildHandler(&record)
		if err != nil {
			return ChildNotification{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: err}
		}

		return ChildNotification{Kind: kind, Child: child}, nil
	default:
		mapping, err := decodeMappingEvent(kind, &record)
		if err != nil {
			return ChildNotification{}, &os.PathError{Op: "read", Path: "userfaultfd", Err: err}
		}

		return ChildNotification{Kind: kind, Mapping: mapping}, nil
	}
}

// SetReadDeadline affects pending and future reads. Zero clears the deadline.
// Expiry matches os.ErrDeadlineExceeded. The deadline applies only to reads.
func (c *ChildHandler) SetReadDeadline(deadline time.Time) error {
	return setFaultReadDeadline(c.file, deadline)
}

// Close releases this descriptor and interrupts its readers. Linux releases
// fault waiters when the final reference to their userfaultfd closes. Parent
// and separately owned descendant handles have independent lifetimes.
// Repeated Close matches os.ErrClosed.
func (c *ChildHandler) Close() error {
	if c.file == nil {
		return os.ErrInvalid
	}

	return c.file.Close()
}

// Copy populates missing pages at address with src from the caller's address
// space. Use independent, readable, unchanged source memory until Copy
// returns. Address and length must be page-aligned. Supported flags and byte
// progress follow [Registration.Copy]. Linux validates the child range.
func (c *ChildHandler) Copy(address uint64, src []byte, flags ResolutionFlags) (int, error) {
	span, err := c.resolutionRange(address, len(src), flags & ^(DontWake|ResolveWriteProtected))
	if err != nil {
		return 0, err
	}

	var pin runtime.Pinner
	pin.Pin(unsafe.SliceData(src))
	defer pin.Unpin()
	source := uint64(uintptr(unsafe.Pointer(unsafe.SliceData(src))))
	return copyPages(c.file, span, source, flags)
}

// Zero populates missing pages with zeros. The child address and length must
// be page-aligned. It accepts DontWake and reports progress as in Copy.
func (c *ChildHandler) Zero(address uint64, length int, flags ResolutionFlags) (int, error) {
	span, err := c.resolutionRange(address, length, flags & ^DontWake)
	if err != nil {
		return 0, err
	}

	return zeroPages(c.file, span, flags)
}

// Continue maps existing backing pages in a minor-fault range. Its address,
// length, flags, and byte progress follow Copy.
func (c *ChildHandler) Continue(address uint64, length int, flags ResolutionFlags) (int, error) {
	span, err := c.resolutionRange(address, length, flags & ^(DontWake|ResolveWriteProtected))
	if err != nil {
		return 0, err
	}

	return continuePages(c.file, span, flags)
}

// WriteProtect makes writes fault on a page-aligned range in the child. An
// ioctl error can leave part of the range changed.
func (c *ChildHandler) WriteProtect(address uint64, length int) error {
	span, err := c.resolutionRange(address, length, 0)
	if err != nil {
		return err
	}

	return protectPages(c.file, span, writeProtectModeSet)
}

// ClearWriteProtection removes protection from a page-aligned range in the
// child. DontWake defers waking fault waiters until Wake.
func (c *ChildHandler) ClearWriteProtection(address uint64, length int, flags ResolutionFlags) error {
	span, err := c.resolutionRange(address, length, flags & ^DontWake)
	if err != nil {
		return err
	}

	var mode uint64
	if flags&DontWake != 0 {
		mode = writeProtectModeDontWake
	}
	return protectPages(c.file, span, mode)
}

// Wake resumes waiters in a page-aligned range in the child. It leaves page
// contents and protection unchanged. An unresolved access can fault again.
func (c *ChildHandler) Wake(address uint64, length int) error {
	span, err := c.resolutionRange(address, length, 0)
	if err != nil {
		return err
	}

	return wakePages(c.file, span)
}

func (c *ChildHandler) resolutionRange(address uint64, length int, invalidFlags ResolutionFlags) (addressRange, error) {
	if c.file == nil {
		return addressRange{}, os.ErrInvalid
	}
	if length <= 0 || invalidFlags != 0 {
		return addressRange{}, os.ErrInvalid
	}

	page := uint64(os.Getpagesize()) //nolint:gosec // The system page size is positive.
	lengthBytes := uint64(length)
	aligned := address%page == 0 && lengthBytes%page == 0
	if !aligned || address > math.MaxUint64-lengthBytes {
		return addressRange{}, os.ErrInvalid
	}

	return addressRange{start: address, length: lengthBytes}, nil
}
