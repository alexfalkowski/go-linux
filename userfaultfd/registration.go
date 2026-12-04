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

// ResolutionFlags is a mask for Copy and Zero. Zero flags wake faulting threads
// after resolving their pages.
type ResolutionFlags uint64

// DontWake suppresses the ioctl's wakeup. A thread interrupted independently
// of the ioctl can retry its fault and use the populated page.
const DontWake ResolutionFlags = 1

// Registration identifies a missing-page registration in a Handler. Its methods
// are safe for concurrent use. Do not copy it. Its zero value owns nothing and
// error-returning operations match os.ErrInvalid. After Unregister or handler
// Close, operations that change the registration match os.ErrClosed.
type Registration struct {
	handler    *Handler
	span       addressRange
	operations Operations
}

// Register subscribes to missing-page faults within an owned mapping. Offset
// and positive length must be page-aligned and fully within region.Bytes().
// Invalid ranges and overlaps with an existing registration on h match
// os.ErrInvalid and EBUSY respectively. Linux determines backing eligibility
// and reports the available resolution operations. Failed registrations return
// nil and leave the mapping caller-owned. A kernel error that could follow
// partial registration triggers cleanup. If cleanup fails, Register also
// closes the handler. See [Handler.Close] for the lifetime of inherited references.
//
// Register borrows the mapping while the kernel registration is active.
// Coordinate its lifetime explicitly, including all calls that can move,
// unmap, or change the registered pages. Start users after successful Register
// and join them before unmapping, even when teardown has already released
// the fault waiters. Pending events must not be used as proof of a live waiter.
func (h *Handler) Register(region *mmap.Region, offset, length int) (_ *Registration, err error) {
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
	if region == nil {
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
	request := registerRequest{span: span, mode: registerMissing}
	if err := h.ioctl(ioctlRegister, unsafe.Pointer(&request)); err != nil {
		closeFile, err = h.rollbackRegistration(span, err)
		return nil, err
	}

	registration := &Registration{handler: h, span: span, operations: request.operations}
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
// normal mapping rules. It leaves the mapping open. A failed ioctl leaves
// the token active and returns the kernel error. Linux may have unregistered
// part of the range. Closing the last reference to the handler's userfaultfd
// drops any remaining registrations.
// After a successful Unregister, repeated calls match os.ErrClosed.
func (r *Registration) Unregister() error {
	if r.handler == nil {
		return os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	if err := r.stateError(); err != nil {
		return err
	}
	span := r.span
	if err := h.ioctl(ioctlUnregister, unsafe.Pointer(&span)); err != nil {
		return os.NewSyscallError("UFFDIO_UNREGISTER", err)
	}
	h.eventMu.Lock()
	delete(h.registrations, r)
	h.eventMu.Unlock()
	return nil
}

// Copy populates missing pages at offset with src. The offset and source
// length must describe a page-aligned range inside the registration. Keep src
// readable and unchanged until Copy returns. Use independent, readable memory
// for the source and resolver. Copy rejects a source that overlaps a range
// registered with this handler. Callers must keep sources outside unresolved
// ranges managed by other handlers as well.
//
// Copy and Zero return the byte progress reported by the kernel alongside any
// error, including positive progress with EAGAIN. They do not retry mutations.
// Unknown flags or invalid ranges match os.ErrInvalid. If the range does not
// support the operation, the result matches EOPNOTSUPP.
func (r *Registration) Copy(offset int, src []byte, flags ResolutionFlags) (int, error) {
	if r.handler == nil {
		return 0, os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.resolutionRange(offset, len(src), OpCopy, flags)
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

// Zero populates missing pages with zeros. The range, flags, progress, and
// errors follow Copy's contract. Linux may offer Copy without Zero for a backing.
func (r *Registration) Zero(offset, length int, flags ResolutionFlags) (int, error) {
	if r.handler == nil {
		return 0, os.ErrInvalid
	}
	h := r.handler
	h.controlMu.Lock()
	defer h.controlMu.Unlock()

	span, err := r.resolutionRange(offset, length, OpZero, flags)
	if err != nil {
		return 0, err
	}
	request := zeroRequest{span: span, mode: flags}
	err = h.ioctl(ioctlZero, unsafe.Pointer(&request))
	return resolutionResult("UFFDIO_ZEROPAGE", request.zeroed, err)
}

// Wake resumes fault waiters in the page-aligned range after Copy or Zero with
// DontWake. Wake does not populate pages. A missing page may fault again.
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

func (r *Registration) resolutionRange(offset, length int, operation Operations, flags ResolutionFlags) (addressRange, error) {
	if err := r.stateError(); err != nil {
		return addressRange{}, err
	}
	size := int(r.span.length) //nolint:gosec // Register bounds this length to the Go slice.
	if flags & ^DontWake != 0 || !validRange(size, offset, length) {
		return addressRange{}, os.ErrInvalid
	}
	if r.operations&operation == 0 {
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
