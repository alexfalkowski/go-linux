//go:build linux

package sysvipc

import (
	"io/fs"
	"math"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// QueueSettings contains the fields replaced together by [Queue.Set].
type QueueSettings struct {
	// MaxBytes limits both total queued payload bytes and the number of messages,
	// including empty messages. Set accepts values up to [math.MaxInt32].
	MaxBytes uint64
	// OwnerUID is the owner's UID in the caller's user namespace.
	// Stat reports the overflow UID for an unmapped owner.
	OwnerUID uint32
	// OwnerGID is the owner's GID in the caller's user namespace.
	// Stat reports the overflow GID for an unmapped group.
	OwnerGID uint32
	// Permissions holds the low nine mode bits. Linux ignores the execute bits.
	Permissions fs.FileMode
}

// QueueStat describes one kernel snapshot. Times have whole-second resolution.
type QueueStat struct {
	// LastSend records the most recent successful send. It is zero before the first send.
	LastSend time.Time
	// LastReceive records the most recent successful receive. It is zero before the first receive.
	LastReceive time.Time
	// LastChange records creation or the most recent settings change.
	LastChange time.Time
	// Settings contains the current ownership, permissions, and capacity.
	Settings QueueSettings
	// Bytes counts payload bytes currently queued, excluding message headers.
	Bytes uint64
	// Messages counts all queued messages, including those with empty payloads.
	Messages uint64
	// Key is the lookup key, or Private for a queue created without one.
	Key Key
	// CreatorUID is the creator's UID in the caller's user namespace, or the overflow UID if unmapped.
	CreatorUID uint32
	// CreatorGID is the creator's GID in the caller's user namespace, or the overflow GID if unmapped.
	CreatorGID uint32
	// LastSendPID identifies the last sender. It is zero before the first send or if the PID is outside the caller's PID namespace.
	LastSendPID int32
	// LastReceivePID identifies the last receiver. It is zero before the first receive or if the PID is outside the caller's PID namespace.
	LastReceivePID int32
}

// NewQueue creates a queue with the namespace's default capacity. For a
// nonzero key, creation is exclusive and fails with EEXIST if the key is in use.
// Use Private to get a fresh ID without a lookup key. Permissions must contain
// only the nine permission bits. Linux applies them independently of umask.
func NewQueue(key Key, permissions fs.FileMode) (*Queue, error) {
	if permissions != permissions.Perm() {
		return nil, os.ErrInvalid
	}

	return getQueue(key, ipcCreate|ipcExclusive|uintptr(permissions))
}

// OpenQueue looks up an existing queue by its nonzero key. The kernel checks
// access when the caller performs queue operations.
func OpenQueue(key Key) (*Queue, error) {
	if key == Private {
		return nil, os.ErrInvalid
	}

	return getQueue(key, 0)
}

// QueueFromID makes a queue address from a nonnegative ID received from a peer.
// It performs no syscall. Each operation checks the ID and the caller's access
// in the current IPC namespace. Use it only with an ID from that namespace.
func QueueFromID(id QueueID) (*Queue, error) {
	if id < 0 {
		return nil, os.ErrInvalid
	}

	return &Queue{id: id, valid: true}, nil
}

// Queue addresses a System V message queue by ID in the calling thread's IPC
// namespace. Its methods can be called concurrently. It holds no descriptor
// or kernel reference, and dropping it has no effect on the queue. The owner
// calls Remove to discard the queue. Operations on a zero or nil Queue return
// os.ErrInvalid.
type Queue struct {
	id    QueueID
	valid bool
}

// ID returns the queue's numeric address, or -1 for a zero or nil Queue. It
// continues to return that address after removal and does not check liveness.
func (q *Queue) ID() QueueID {
	if q == nil || !q.valid {
		return -1
	}
	return q.id
}

// Send sends one whole message with a positive type. An empty payload is valid.
// A payload larger than the IPC namespace's maximum message size returns EINVAL.
// Nonblocking returns EAGAIN if the queue is full. An interrupted wait returns
// EINTR, and removal while waiting returns EIDRM. Send does not retry.
func (q *Queue) Send(payload []byte, messageType MessageType, wait WaitMode) error {
	id := q.ID()
	if id < 0 || messageType <= 0 {
		return os.ErrInvalid
	}

	flags, err := wait.flags()
	if err != nil {
		return err
	}
	// Linux caps the namespace's msgmax sysctl at INT_MAX.
	if len(payload) > math.MaxInt32 {
		return unix.EINVAL
	}

	words, text := messageBuffer(len(payload))
	words[0] = int64(messageType)
	copy(text, payload)
	_, _, errno := unix.Syscall6(unix.SYS_MSGSND, uintptr(id), uintptr(unsafe.Pointer(&words[0])), uintptr(len(payload)), flags, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// Receive consumes one selected message and returns the bytes copied and its
// positive type. On error the caller's buffer is unchanged and both results
// are zero. Nonblocking returns ENOMSG if no message matches. An interrupted
// wait returns EINTR, and removal while waiting returns EIDRM.
func (q *Queue) Receive(buffer []byte, options ReceiveOptions) (int, MessageType, error) {
	id := q.ID()
	if id < 0 || len(buffer) > math.MaxInt-messagePadding {
		return 0, 0, os.ErrInvalid
	}

	messageType, selection, err := options.Select.native()
	if err != nil {
		return 0, 0, err
	}

	wait, err := options.Wait.flags()
	if err != nil {
		return 0, 0, err
	}

	truncation, err := options.Truncation.flags()
	if err != nil {
		return 0, 0, err
	}

	words, text := messageBuffer(len(buffer))
	flags := selection | wait | truncation
	nativeType := uintptr(messageType) //nolint:gosec // The syscall takes the bits of a signed 64-bit long.
	count, _, errno := unix.Syscall6(unix.SYS_MSGRCV, uintptr(id), uintptr(unsafe.Pointer(&words[0])), uintptr(len(buffer)), nativeType, flags, 0)
	if errno != 0 {
		return 0, 0, errno
	}

	copy(buffer, text[:count])
	return int(count), MessageType(words[0]), nil
}

// Stat reads the queue's ownership, permissions, counts, capacity and activity.
// The kernel requires read access and reports times at whole-second resolution.
func (q *Queue) Stat() (QueueStat, error) {
	var descriptor queueDescriptor
	if err := q.control(ipcStat, &descriptor); err != nil {
		return QueueStat{}, err
	}

	return descriptor.stat(), nil
}

// Set replaces the owner UID and GID, permission bits, and byte limit in a
// single kernel operation. All fields are applied, including zeros. The
// creator, owner, or an appropriately privileged caller can set them. Set
// returns [os.ErrInvalid] for MaxBytes above [math.MaxInt32]. Submitting a
// limit above the IPC namespace default requires CAP_SYS_RESOURCE in the
// initial user namespace, even when retaining the current limit. To preserve
// ownership, the owner UID and GID must be mapped in the caller's user namespace.
func (q *Queue) Set(settings QueueSettings) error {
	invalidPermissions := settings.Permissions != settings.Permissions.Perm()
	// Linux IPC_SET takes a signed int limit internally despite its unsigned long ABI field.
	invalidCapacity := settings.MaxBytes > math.MaxInt32
	if invalidPermissions || invalidCapacity {
		return os.ErrInvalid
	}

	descriptor := queueDescriptor{
		Perm:     unix.SysvIpcPerm{Uid: settings.OwnerUID, Gid: settings.OwnerGID, Mode: uint32(settings.Permissions)},
		MaxBytes: settings.MaxBytes,
	}
	return q.control(ipcSet, &descriptor)
}

// Remove immediately deletes the queue and discards its messages. Blocked
// senders and receivers are woken with EIDRM. Subsequent operations on the old
// ID usually fail with EINVAL. Queue does not retain a reference across removal.
func (q *Queue) Remove() error {
	return q.control(ipcRemove, nil)
}

func (q *Queue) control(command uintptr, descriptor *queueDescriptor) error {
	id := q.ID()
	if id < 0 {
		return os.ErrInvalid
	}

	_, _, errno := unix.Syscall(unix.SYS_MSGCTL, uintptr(id), command, uintptr(unsafe.Pointer(descriptor)))
	if errno != 0 {
		return errno
	}
	return nil
}

func getQueue(key Key, flags uintptr) (*Queue, error) {
	nativeKey := uintptr(key) //nolint:gosec // The kernel reads the low 32 bits as a signed key_t.
	id, _, errno := unix.Syscall(unix.SYS_MSGGET, nativeKey, flags, 0)
	if errno != 0 {
		return nil, errno
	}

	return &Queue{id: QueueID(id), valid: true}, nil //nolint:gosec // msgget returns a nonnegative kernel int.
}
