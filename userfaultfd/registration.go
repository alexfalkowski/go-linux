//go:build linux

package userfaultfd

import (
	"errors"
	"os"
	"runtime"
	"unsafe"

	"github.com/alexfalkowski/go-linux/v2/mmap"
	"golang.org/x/sys/unix"
)

// RegistrationModes selects independent fault types. Combine modes with |.
type RegistrationModes uint64

// Missing reports accesses that need a new page.
const Missing RegistrationModes = 1 << 0

// WriteProtect reports writes to pages protected through the registration.
const WriteProtect RegistrationModes = 1 << 1

// Minor reports accesses to cached backing pages without a page-table entry.
const Minor RegistrationModes = 1 << 2

// ResolutionFlags selects options for resolution. Zero flags wake faulting
// threads after resolving their pages.
type ResolutionFlags uint64

// DontWake suppresses the ioctl's wakeup. A thread interrupted independently
// of the ioctl can retry its access before an explicit Wake.
const DontWake ResolutionFlags = 1

// ResolveWriteProtected makes Copy or Continue install a write-protected
// page atomically. The registration must support write protection.
const ResolveWriteProtected ResolutionFlags = 1 << 1

// Registration identifies a registered range in a Handler. Its methods
// are safe for concurrent use. Do not copy it. Its zero value owns nothing and
// error-returning operations match os.ErrInvalid. After Unregister or handler
// Close, operations that change the registration match os.ErrClosed.
type Registration struct {
	handler    *Handler
	span       addressRange
	operations Operations
	modes      RegistrationModes
}

// Register subscribes to missing-page faults within an owned mapping.
// It is equivalent to RegisterWithModes with Missing.
func (h *Handler) Register(region *mmap.Region, offset, length int) (*Registration, error) {
	return h.RegisterWithModes(region, offset, length, Missing)
}

// RegisterWithModes subscribes to the selected faults within an owned mapping.
// Modes must specify at least one supported bit. Offset and positive length
// must be page-aligned and fully within region.Bytes().
// Invalid modes or ranges match os.ErrInvalid. Overlaps with an existing
// registration on h match EBUSY. Linux determines backing eligibility and
// alignment, and reports the available resolution operations. Failed registrations
// return nil and leave the mapping caller-owned. A kernel error that could follow
// partial registration triggers cleanup. If cleanup fails, RegisterWithModes also
// closes the handler. See [Handler.Close] for the lifetime of inherited references.
//
// The handler borrows the mapping while the kernel registration is active.
// Coordinate its lifetime explicitly, including all calls that can move,
// unmap, or change the registered pages. Start users after successful Register
// and join them before unmapping, even when teardown has already released
// the fault waiters. Pending events must not be used as proof of a live waiter.
func (h *Handler) RegisterWithModes(region *mmap.Region, offset, length int, modes RegistrationModes) (_ *Registration, err error) {
	h.controlMu.Lock()
	closeFile := false
	defer func() {
		h.controlMu.Unlock()
		if closeFile {
			err = errors.Join(err, h.file.Close())
		}
	}()
	if err := h.stateError(); err != nil {
		return nil, err
	}
	validModes := modes != 0 && modes & ^(Missing|WriteProtect|Minor) == 0
	if region == nil || !validModes {
		return nil, os.ErrInvalid
	}
	data := region.Bytes()
	if !validRange(len(data), offset, length) {
		return nil, os.ErrInvalid
	}

	lengthBytes := uint64(length) //nolint:gosec // validRange bounds length to the mapping.
	span := addressRange{start: uint64(uintptr(unsafe.Pointer(&data[offset]))), length: lengthBytes}
	for registration := range h.registrations {
		if span.overlaps(registration.span) {
			return nil, os.NewSyscallError("UFFDIO_REGISTER", unix.EBUSY)
		}
	}
	request := registerRequest{span: span, mode: modes}
	if err := h.ioctl(ioctlRegister, unsafe.Pointer(&request)); err != nil {
		closeFile, err = h.rollbackRegistration(span, err)
		return nil, err
	}

	registration := &Registration{handler: h, span: span, operations: request.operations, modes: modes}
	h.eventMu.Lock()
	h.registrations[registration] = struct{}{}
	h.eventMu.Unlock()
	return registration, nil
}

// Caller holds controlMu. If rollback fails, retire all tokens before the
// caller releases the lock and closes the descriptor.
func (h *Handler) rollbackRegistration(span addressRange, cause error) (bool, error) {
	registerErr := os.NewSyscallError("UFFDIO_REGISTER", cause)
	// Linux can fail a VMA update or the ioctl's output write after changing
	// part of the range. Other errors reject it before registration.
	if errors.Is(cause, unix.ENOMEM) || errors.Is(cause, unix.EFAULT) {
		if err := h.ioctl(ioctlUnregister, unsafe.Pointer(&span)); err != nil {
			h.retireRegistrations()
			return true, errors.Join(registerErr, os.NewSyscallError("UFFDIO_UNREGISTER", err))
		}
	}
	return false, registerErr
}

// Operations returns the kernel's resolution mask for this range. The
// snapshot remains available after teardown. The zero registration returns zero.
func (r *Registration) Operations() Operations {
	return r.operations
}

// Unregister removes the registration and lets pending faults retry under
// normal mapping rules. It leaves the mapping open. A UFFDIO_UNREGISTER error
// leaves the token active, even if Linux removed part of the range.
// Once removal succeeds, repeated calls match os.ErrClosed. If the subsequent
// UFFDIO_WAKE fails, Unregister retires every registration and closes the
// handler, returning the wake error and any close error. Waiters can retry
// when the last reference to the userfaultfd closes (see [Handler.Close]).
func (r *Registration) Unregister() error {
	if r.handler == nil {
		return os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()

	if err := r.stateError(); err != nil {
		h.controlMu.Unlock()
		return err
	}
	span := r.span
	if err := h.ioctl(ioctlUnregister, unsafe.Pointer(&span)); err != nil {
		h.controlMu.Unlock()
		return os.NewSyscallError("UFFDIO_UNREGISTER", err)
	}

	// Linux 7.0 wakes waiters during UFFDIO_UNREGISTER only for ranges
	// registered with Missing. Wake the other modes before reusing the range.
	if r.modes&Missing == 0 {
		if err := h.ioctl(ioctlWake, unsafe.Pointer(&span)); err != nil {
			// An unread fault may still carry this address. Prevent reuse
			// before releasing controlMu, as on a failed registration rollback.
			h.retireRegistrations()
			h.controlMu.Unlock()
			return errors.Join(os.NewSyscallError("UFFDIO_WAKE", err), h.file.Close())
		}
	}
	h.eventMu.Lock()
	delete(h.registrations, r)
	h.eventMu.Unlock()
	h.controlMu.Unlock()
	return nil
}

// Copy populates missing pages at offset with src. The offset and source
// length must describe a page-aligned range inside the registration. Keep src
// readable and unchanged until Copy returns. Use independent, readable memory
// for the source and resolver. Copy rejects a source that overlaps a range
// registered with this handler. Callers must keep sources outside unresolved
// ranges managed by other handlers as well.
//
// Copy accepts DontWake and ResolveWriteProtected. It returns the byte progress
// reported by the kernel alongside any error, including positive progress with
// EAGAIN. Copy does not retry mutations.
// Unknown flags or invalid ranges match os.ErrInvalid. If the range does not
// support the operation, the result matches EOPNOTSUPP.
func (r *Registration) Copy(offset int, src []byte, flags ResolutionFlags) (int, error) {
	if r.handler == nil {
		return 0, os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.populateRange(offset, len(src), OpCopy, flags)
	if err != nil {
		return 0, err
	}
	// The kernel ABI embeds the source as an integer. Pin a Go allocation
	// across the ioctl so the runtime cannot move stack-backed source bytes.
	var pin runtime.Pinner
	pin.Pin(unsafe.SliceData(src))
	defer pin.Unpin()
	source := addressRange{start: uint64(uintptr(unsafe.Pointer(unsafe.SliceData(src)))), length: span.length}
	for registration := range h.registrations {
		if source.overlaps(registration.span) {
			return 0, os.ErrInvalid
		}
	}
	request := copyRequest{destination: span.start, source: source.start, length: span.length, mode: flags}
	err = h.ioctl(ioctlCopy, unsafe.Pointer(&request))
	return resolutionResult("UFFDIO_COPY", request.copied, err)
}

// Zero populates missing pages with zeros. It accepts DontWake. The range,
// progress, and errors follow Copy's contract. Hugetlb supports Copy without Zero.
func (r *Registration) Zero(offset, length int, flags ResolutionFlags) (int, error) {
	if r.handler == nil {
		return 0, os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.resolutionRange(offset, length, OpZero, flags & ^DontWake)
	if err != nil {
		return 0, err
	}
	request := zeroRequest{span: span, mode: flags}
	err = h.ioctl(ioctlZero, unsafe.Pointer(&request))
	return resolutionResult("UFFDIO_ZEROPAGE", request.zeroed, err)
}

// Continue maps existing backing pages in a minor-fault registration. The
// range, flags, byte progress, and errors follow Copy's contract. Linux can
// return EFAULT if a backing page is absent. Keep the backing pages available
// while resolving the fault.
func (r *Registration) Continue(offset, length int, flags ResolutionFlags) (int, error) {
	if r.handler == nil {
		return 0, os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.populateRange(offset, length, OpContinue, flags)
	if err != nil {
		return 0, err
	}
	request := continueRequest{span: span, mode: flags}
	err = h.ioctl(ioctlContinue, unsafe.Pointer(&request))
	return resolutionResult("UFFDIO_CONTINUE", request.mapped, err)
}

// WriteProtect makes writes to the page-aligned range fault. Protection of
// unpopulated anonymous pages requires WriteProtectUnpopulated. Shmem and
// hugetlb protect unpopulated pages by default. Invalid ranges match
// os.ErrInvalid, and a registration without write protection matches EOPNOTSUPP.
// An ioctl error can leave part of the range changed.
func (r *Registration) WriteProtect(offset, length int) error {
	return r.writeProtect(offset, length, writeProtectModeSet, 0)
}

// ClearWriteProtection removes protection and lets writes retry. DontWake
// defers the wakeup until Wake. The range and errors follow WriteProtect's
// contract. Flags other than DontWake match os.ErrInvalid.
func (r *Registration) ClearWriteProtection(offset, length int, flags ResolutionFlags) error {
	var mode uint64
	if flags&DontWake != 0 {
		mode = writeProtectModeDontWake
	}
	return r.writeProtect(offset, length, mode, flags & ^DontWake)
}

func (r *Registration) writeProtect(offset, length int, mode uint64, invalidFlags ResolutionFlags) error {
	if r.handler == nil {
		return os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.resolutionRange(offset, length, OpWriteProtect, invalidFlags)
	if err != nil {
		return err
	}
	request := writeProtectRequest{span: span, mode: mode}
	return os.NewSyscallError("UFFDIO_WRITEPROTECT", h.ioctl(ioctlWriteProtect, unsafe.Pointer(&request)))
}

// Wake resumes fault waiters in the page-aligned range after a resolution
// with DontWake. Wake leaves page contents and protection unchanged. An
// unresolved access may fault again.
func (r *Registration) Wake(offset, length int) error {
	if r.handler == nil {
		return os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.resolutionRange(offset, length, OpWake, 0)
	if err != nil {
		return err
	}
	return os.NewSyscallError("UFFDIO_WAKE", h.ioctl(ioctlWake, unsafe.Pointer(&span)))
}

// Both population ioctls use the same mode bits and require the registered
// write-protection mode to install a protected page.
func (r *Registration) populateRange(offset, length int, operation Operations, flags ResolutionFlags) (addressRange, error) {
	if flags&ResolveWriteProtected != 0 {
		operation |= OpWriteProtect
	}
	return r.resolutionRange(offset, length, operation, flags & ^(DontWake|ResolveWriteProtected))
}

func (r *Registration) resolutionRange(offset, length int, operations Operations, invalidFlags ResolutionFlags) (addressRange, error) {
	if err := r.stateError(); err != nil {
		return addressRange{}, err
	}
	size := int(r.span.length) //nolint:gosec // Register bounds this length to the Go slice.
	if invalidFlags != 0 || !validRange(size, offset, length) {
		return addressRange{}, os.ErrInvalid
	}
	if r.operations&operations != operations {
		return addressRange{}, unix.EOPNOTSUPP
	}
	start := r.span.start + uint64(offset) //nolint:gosec // validRange bounds offset to the registration.
	sizeBytes := uint64(length)            //nolint:gosec // validRange bounds length to the registration.
	return addressRange{start: start, length: sizeBytes}, nil
}

func (r *Registration) stateError() error {
	if _, active := r.handler.registrations[r]; !active {
		return os.ErrClosed
	}
	return nil
}

func validRange(size, offset, length int) bool {
	page := os.Getpagesize()
	aligned := offset%page == 0 && length%page == 0
	within := offset >= 0 && length > 0 && offset <= size && length <= size-offset
	return aligned && within
}
