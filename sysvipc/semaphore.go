//go:build linux

package sysvipc

import (
	"fmt"
	"io/fs"
	"math"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// SemaphoreSetID is a kernel semaphore set identifier in one IPC namespace.
// Zero can identify a live set. A negative value is invalid.
type SemaphoreSetID int32

// SemaphoreIndex is a zero-based semaphore position within a set. Batch
// operations and waiter counts accept indices through [math.MaxUint16].
// Value and PID controls accept indices through [math.MaxInt32]. Linux checks
// the actual set size.
type SemaphoreIndex uint32

// SemaphoreFlags are independent choices for one operation in a batch.
// Zero allows waiting and leaves undo state alone.
type SemaphoreFlags uint8

// SemaphoreNowait returns EAGAIN if this operation would wait. Earlier
// operations in the batch then leave values and undo state unchanged.
const SemaphoreNowait SemaphoreFlags = 1 << 0

// SemaphoreUndo records an inverse adjustment in the caller's Linux undo
// state. Linux applies accumulated adjustments when the last task sharing
// that state exits or drops it, clamping values to the supported range. Go
// threads share undo state by default. Entering or unsharing an IPC namespace
// detaches the calling thread from its previous undo state. A reservation made
// afterward can be undone when that thread exits while the process is still
// running. A forked child starts with its own state unless it shares the
// parent's undo list through CLONE_SYSVSEM. Exec preserves it.
const SemaphoreUndo SemaphoreFlags = 1 << 1

// SemaphoreOperation describes one adjustment or condition within an atomic batch.
type SemaphoreOperation struct {
	// Adjustment adds a positive value, subtracts the magnitude of a negative
	// value when enough is available, or waits for zero when the adjustment is zero.
	Adjustment int16
	// Flags controls waiting and undo for this operation.
	Flags SemaphoreFlags
	// Index selects a semaphore in the set. Zero selects its first semaphore.
	Index SemaphoreIndex
}

// SemaphoreSettings contains the fields replaced together by [SemaphoreSet.Set].
type SemaphoreSettings struct {
	// OwnerUID is the owner's UID in the caller's user namespace, or the overflow UID if unmapped.
	OwnerUID uint32
	// OwnerGID is the owner's GID in the caller's user namespace, or the overflow GID if unmapped.
	OwnerGID uint32
	// Permissions holds the low nine mode bits. Linux ignores the execute bits.
	Permissions fs.FileMode
}

// SemaphoreStat describes one set snapshot. Times have whole-second resolution.
type SemaphoreStat struct {
	// LastOperation records the most recent successful batch or exit undo
	// processing. It is zero before the first operation.
	LastOperation time.Time
	// LastChange records creation or the most recent IPC_SET, SETVAL, or SETALL.
	LastChange time.Time
	// Count is the fixed number of semaphores in the set.
	Count uint64
	// Settings contains the current ownership and permissions.
	Settings SemaphoreSettings
	// Key is the set's lookup key, or Private for a set created without one.
	Key Key
	// CreatorUID is the creator's UID in the caller's user namespace, or the overflow UID if unmapped.
	CreatorUID uint32
	// CreatorGID is the creator's GID in the caller's user namespace, or the overflow GID if unmapped.
	CreatorGID uint32
}

// NewSemaphoreSet creates a set of count semaphores initially set to zero on
// Linux. Use Private for a fresh ID without a lookup key. A nonzero key is
// exclusive and fails with EEXIST if in use. Count must be positive and fit
// a signed 32-bit integer. Linux enforces the namespace's configured limits.
// Permissions must contain only the nine permission bits, applied without umask.
func NewSemaphoreSet(key Key, count int, permissions fs.FileMode) (*SemaphoreSet, error) {
	invalidCount := count <= 0 || count > math.MaxInt32
	invalidPermissions := permissions != permissions.Perm()
	if invalidCount || invalidPermissions {
		return nil, os.ErrInvalid
	}

	return getSemaphoreSet(key, uintptr(count), ipcCreate|ipcExclusive|uintptr(permissions))
}

// NewSemaphoreSetWithValues creates one semaphore per value with [NewSemaphoreSet]
// and calls [SemaphoreSet.SetValue] in index order. Values must be nonempty
// and the caller needs alter permission. The caller removes a successful set.
//
// Initialization is not atomic. Peers can open a keyed set before it is ready.
// Use [Private] and share the ID after success or coordinate access separately.
// On failure the result is nil. If removing a newly created set also fails,
// the error includes the set ID and wraps both errors.
func NewSemaphoreSetWithValues(key Key, values []uint16, permissions fs.FileMode) (*SemaphoreSet, error) {
	// Keep creation, indexed writes and cleanup in the same IPC namespace.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	set, err := NewSemaphoreSet(key, len(values), permissions)
	if err != nil {
		return nil, err
	}

	for index, value := range values {
		if err := set.SetValue(SemaphoreIndex(index), value); err != nil {
			if removeErr := set.Remove(); removeErr != nil {
				return nil, fmt.Errorf("%w (removing semaphore set %d: %w)", err, set.ID(), removeErr)
			}
			return nil, err
		}
	}
	return set, nil
}

// OpenSemaphoreSet looks up an existing set by its nonzero key. The kernel
// checks access when the caller performs operations on the set.
func OpenSemaphoreSet(key Key) (*SemaphoreSet, error) {
	if key == Private {
		return nil, os.ErrInvalid
	}

	return getSemaphoreSet(key, 0, 0)
}

// SemaphoreSetFromID makes a set address from a nonnegative ID without a
// syscall. Use it only with an ID from the intended IPC namespace.
func SemaphoreSetFromID(id SemaphoreSetID) (*SemaphoreSet, error) {
	if id < 0 {
		return nil, os.ErrInvalid
	}

	return &SemaphoreSet{id: id, valid: true}, nil
}

// SemaphoreSet addresses a persistent set by ID in the calling thread's IPC
// namespace. Its methods can be called concurrently. Dropping the address
// has no effect on the set. The owner calls Remove to delete it. Operations
// on a zero or nil SemaphoreSet return [os.ErrInvalid].
type SemaphoreSet struct {
	id    SemaphoreSetID
	valid bool
}

// ID returns the numeric set address, or -1 for a zero or nil SemaphoreSet.
// It continues to return that address after removal and does not check liveness.
func (s *SemaphoreSet) ID() SemaphoreSetID {
	if s == nil || !s.valid {
		return -1
	}
	return s.id
}

// Operate applies a nonempty batch in order as one atomic kernel operation.
// A batch containing only zero waits requires read access. Adjustments
// require alter access. A blocked call may occupy an OS thread. An operation
// with SemaphoreNowait returns EAGAIN if it would block. An interrupted wait
// returns EINTR and removal during a wait returns EIDRM. On failure, no
// adjustments in the batch apply. Operate never retries.
func (s *SemaphoreSet) Operate(operations []SemaphoreOperation) error {
	return s.operate(operations, nil)
}

// OperateTimed applies a batch with a relative monotonic kernel timeout. Zero
// allows immediate completion only and a negative duration returns
// [os.ErrInvalid]. Expiration returns EAGAIN. Linux can round up the interval
// and schedule the caller later. SemaphoreNowait still applies per operation.
// The same atomicity and interruption rules as [SemaphoreSet.Operate] apply.
func (s *SemaphoreSet) OperateTimed(operations []SemaphoreOperation, timeout time.Duration) error {
	if timeout < 0 {
		return os.ErrInvalid
	}

	nativeTimeout := unix.NsecToTimespec(timeout.Nanoseconds())
	return s.operate(operations, &nativeTimeout)
}

// Stat reads the set's ownership, permissions, size and activity times.
// Linux requires read access.
func (s *SemaphoreSet) Stat() (SemaphoreStat, error) {
	var descriptor semaphoreDescriptor
	err := s.controlDescriptor(ipcStat, &descriptor)
	if err != nil {
		return SemaphoreStat{}, err
	}

	return descriptor.stat(), nil
}

// Set replaces the owner UID and GID and the permission bits together. All
// fields are applied, including zeros. The creator, owner, or an appropriately
// privileged caller can set them. To preserve ownership, both owner IDs must
// be mapped in the caller's user namespace.
func (s *SemaphoreSet) Set(settings SemaphoreSettings) error {
	if settings.Permissions != settings.Permissions.Perm() {
		return os.ErrInvalid
	}

	descriptor := semaphoreDescriptor{
		perm: unix.SysvIpcPerm{Uid: settings.OwnerUID, Gid: settings.OwnerGID, Mode: uint32(settings.Permissions)},
	}
	return s.controlDescriptor(ipcSet, &descriptor)
}

// Value reads the current value of one semaphore. Linux requires read access.
func (s *SemaphoreSet) Value(index SemaphoreIndex) (uint16, error) {
	value, err := s.control(index, semGetValue, 0)
	if err != nil {
		return 0, err
	}

	return uint16(value), nil //nolint:gosec // GETVAL returns a value from 0 through 32767.
}

// SetValue replaces one value, clears all pending undo adjustments for that
// index, and can wake waiting batches. Linux requires alter access and
// returns ERANGE for values above 32767.
func (s *SemaphoreSet) SetValue(index SemaphoreIndex, value uint16) error {
	_, err := s.control(index, semSetValue, uintptr(value))
	return err
}

// LastPID returns the last recorded operator's PID in the caller's PID
// namespace. It is zero before any operation or when the PID is not visible
// there. Linux records successful batches, value assignments and exit undo
// adjustments. Reading the PID requires read access.
func (s *SemaphoreSet) LastPID(index SemaphoreIndex) (int, error) {
	return s.control(index, semGetPID, 0)
}

// WaitingForIncrease counts tasks whose batch is currently blocked on an
// attempted decrement of this semaphore. Linux requires read access.
func (s *SemaphoreSet) WaitingForIncrease(index SemaphoreIndex) (int, error) {
	return s.waiterCount(index, semGetWaitingForIncrease)
}

// WaitingForZero counts tasks whose batch is currently blocked on a
// zero-value condition at this index. Linux requires read access.
func (s *SemaphoreSet) WaitingForZero(index SemaphoreIndex) (int, error) {
	return s.waiterCount(index, semGetWaitingForZero)
}

// Remove immediately deletes the set. Blocked batches return EIDRM and
// subsequent operations on the old ID usually fail with EINVAL. The creator,
// owner, or an appropriately privileged caller can remove a set.
func (s *SemaphoreSet) Remove() error {
	_, err := s.control(0, ipcRemove, 0)
	return err
}

func (s *SemaphoreSet) operate(operations []SemaphoreOperation, timeout *unix.Timespec) error {
	id := s.ID()
	if id < 0 || len(operations) == 0 {
		return os.ErrInvalid
	}
	// The namespace's semopm limit is a signed int.
	if len(operations) > math.MaxInt32 {
		return unix.E2BIG
	}

	native := make([]semaphoreOperation, len(operations))
	for i, operation := range operations {
		converted, err := operation.native()
		if err != nil {
			return err
		}

		native[i] = converted
	}

	var errno unix.Errno
	if timeout == nil {
		_, _, errno = unix.Syscall(unix.SYS_SEMOP, uintptr(id), uintptr(unsafe.Pointer(&native[0])), uintptr(len(native)))
	} else {
		_, _, errno = unix.Syscall6(unix.SYS_SEMTIMEDOP, uintptr(id), uintptr(unsafe.Pointer(&native[0])), uintptr(len(native)), uintptr(unsafe.Pointer(timeout)), 0, 0)
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func (s *SemaphoreSet) control(index SemaphoreIndex, command, value uintptr) (int, error) {
	id := s.ID()
	if id < 0 || index > math.MaxInt32 {
		return 0, os.ErrInvalid
	}

	result, _, errno := unix.Syscall6(unix.SYS_SEMCTL, uintptr(id), uintptr(index), command, value, 0, 0)
	if errno != 0 {
		return 0, errno
	}

	return int(result), nil
}

func (s *SemaphoreSet) waiterCount(index SemaphoreIndex, command uintptr) (int, error) {
	// Linux's waiter-count implementation narrows the control index to unsigned short.
	if index > math.MaxUint16 {
		return 0, os.ErrInvalid
	}

	return s.control(index, command, 0)
}

func (s *SemaphoreSet) controlDescriptor(command uintptr, descriptor *semaphoreDescriptor) error {
	id := s.ID()
	if id < 0 {
		return os.ErrInvalid
	}

	_, _, errno := unix.Syscall6(unix.SYS_SEMCTL, uintptr(id), 0, command, uintptr(unsafe.Pointer(descriptor)), 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func getSemaphoreSet(key Key, count, flags uintptr) (*SemaphoreSet, error) {
	nativeKey := uintptr(key) //nolint:gosec // The kernel reads the low 32 bits as a signed key_t.
	id, _, errno := unix.Syscall(unix.SYS_SEMGET, nativeKey, count, flags)
	if errno != 0 {
		return nil, errno
	}

	return &SemaphoreSet{id: SemaphoreSetID(id), valid: true}, nil //nolint:gosec // semget returns a nonnegative kernel int.
}
