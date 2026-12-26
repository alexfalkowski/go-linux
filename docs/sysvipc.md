# 🤝 System V IPC

Use `github.com/alexfalkowski/go-linux/v7/sysvipc` for Linux System V message
queues, semaphore sets, and shared memory. A supervisor can dispatch typed
jobs, let workers reserve resources in one atomic operation, and share
mapped bytes with them.
Linux needs `CONFIG_SYSVIPC`, permission to call the relevant syscalls, and
available capacity in the intended IPC namespace.

## Create, share, and remove a queue

Create a queue with `NewQueue(key, permissions)`. A nonzero `Key` is a signed
32-bit lookup key and creation is exclusive. Use `OpenQueue(key)` to find an
existing queue. `Private` creates a fresh queue without a lookup key. Use
`QueueFromID(id)` when a peer passes the signed 32-bit `QueueID` in the same
IPC namespace. ID zero can identify a queue. `QueueFromID` validates the ID's
sign locally and the kernel checks the ID and permissions on each operation.
See the [executable worker example](../sysvipc/example_test.go).

The kernel object survives dropping every Go value and exiting the creating
process. The owner calls `Remove` to delete the queue, discard outstanding
messages, and wake blocked senders and receivers with `EIDRM`. Old IDs usually
return `EINVAL` after removal. The IDs are namespace-local addresses that can
be reused over time. Pass them only to cooperating processes in the intended
IPC namespace and coordinate removal and reuse. The zero or nil Go `Queue`
returns `os.ErrInvalid` from operations and reports `-1` from `ID`.

## Send and receive

```go
if err := queue.Send([]byte("rebuild index"), 2, sysvipc.Nonblocking); err != nil {
    return err
}

buffer := make([]byte, 64)
n, kind, err := queue.Receive(buffer, sysvipc.ReceiveOptions{
    Select: sysvipc.MessageSelector{Mode: sysvipc.ExactType, Type: 2},
    Wait:   sysvipc.Nonblocking,
})
if err != nil {
    return err
}
fmt.Printf("%d %s\n", kind, buffer[:n])
```

- `FirstMessage` selects the oldest message. Its selector type is zero.
- `ExactType` selects the oldest message of the specified positive type.
- `LowestTypeAtMost` selects the lowest queued positive type at or below the
  specified positive type, in queue order among messages with that type.
- `ExceptType` selects the oldest message with a different type.

A sent type is a positive signed 64-bit integer on supported architectures.
An empty payload is a message and a successful receive can return zero bytes
with a positive type. Blocking is the default. A nonblocking send on a full
queue returns `EAGAIN`. A nonblocking receive without a matching message
returns `ENOMSG`. Exceeding the namespace's maximum message size returns
`EINVAL` on send. An undersized receive buffer returns `E2BIG` and leaves the
message queued by default. `TruncateMessage` consumes the message and discards
the excess bytes. A failed receive leaves its caller buffer untouched.

Methods can run concurrently. Callers coordinate their own buffers and
protocol sequences. A blocked syscall can occupy an OS thread. The API
returns `EINTR` when Linux interrupts a wait and leaves any retry to the caller.
Linux queue operations provide no Go context, deadline, or polling integration
through this API.

## Inspect and configure a queue

`Stat` reports the key, owner and creator IDs, permission bits, byte capacity,
queued byte and message counts, the last sender and receiver PIDs, and the
creation or last change and last I/O timestamps. Last send and receive times
are zero until those operations occur. PIDs can be zero if Linux cannot
represent them in the caller's PID namespace. The kernel records timestamps
at whole-second resolution.

Set the low nine permission bits on creation. System V queue creation ignores
umask and the execute bits have no access-control meaning. Send requires
write permission. Receive and `Stat` require read permission. `Set` replaces
the owner UID and GID, permission bits, and byte capacity in one operation.
Zero fields are applied literally. The creator, owner, or an appropriately
privileged caller can set or remove a queue.

`Stat` reports owner and creator IDs in the caller's user namespace. An
unmapped UID or GID appears as the kernel's overflow UID or GID. To preserve
ownership when changing settings, read and apply the settings in the same
user namespace with mappings for both owner IDs. Writing back an overflow
ID can change ownership or fail with `EINVAL`. Coordinate concurrent
settings changes with other writers.

`Set` accepts `MaxBytes` from zero through `math.MaxInt32`. Larger values
return `os.ErrInvalid`. The byte limit also caps the message count, including
empty messages. Submitting a value above the IPC namespace default requires
`CAP_SYS_RESOURCE` in the initial user namespace, even when retaining the
current limit. Lowering the limit preserves already queued messages.

The API covers queue-specific send, receive, `IPC_STAT`, `IPC_SET`, and
`IPC_RMID`. Namespace-wide information, enumeration, and the Linux
checkpoint/restore `MSG_COPY` mode are outside this package's queue API. See
[Linux System V IPC](https://man7.org/linux/man-pages/man7/sysvipc.7.html).

## Create, share, and remove a semaphore set

`NewSemaphoreSet(key, count, permissions)` creates `count` semaphores with
initial values of zero. A nonzero key is exclusive on creation and can be
looked up with `OpenSemaphoreSet(key)`. Use `Private` for a fresh set without
a lookup key. Peers can reconstruct an address from the set's
`SemaphoreSetID` with `SemaphoreSetFromID` in the same IPC namespace. The ID
identifies the whole set. A `SemaphoreIndex` identifies one position within
it, starting at zero. An ID of zero can identify a live set.

Use `sysvipc.NewSemaphoreSetWithValues(sysvipc.Private, []uint16{2, 3}, 0o600)`
to start with two slots and three buffers. Supply at least one value and
grant alter permission. The helper calls `SetValue` for each index in order,
including zeros. With a nonzero key, peers can see a partially initialized
set. Coordinate access or share a private ID only after success.

A failed write triggers removal of the new set and returns no set. If removal
also fails, the error includes the set ID and wraps both errors. Check the
set's identity in the same IPC namespace before attempting cleanup.

The kernel set survives the creating process. The creator, owner, or an
appropriately privileged process calls `Remove` to delete it and wake blocked
batches with `EIDRM`. The Go address holds no kernel reference. Operations on
a zero or nil address return `os.ErrInvalid`. IDs can be reused over time, so
coordinate their publication and removal with peers in the intended namespace.

## Reserve resources with one atomic batch

After a supervisor initializes the set and shares its ID, a worker can
reserve one slot and two buffers together.

```go
reservation := []sysvipc.SemaphoreOperation{
    {Index: 0, Adjustment: -1, Flags: sysvipc.SemaphoreUndo},
    {Index: 1, Adjustment: -2, Flags: sysvipc.SemaphoreUndo},
}
if err := set.OperateTimed(reservation, time.Second); err != nil {
    return err
}

// After finishing the work, restore capacity and offset the pending undo entries.
return set.Operate([]sysvipc.SemaphoreOperation{
    {Index: 0, Adjustment: 1, Flags: sysvipc.SemaphoreUndo},
    {Index: 1, Adjustment: 2, Flags: sysvipc.SemaphoreUndo},
})
```

Linux evaluates the operations in slice order and commits the whole batch
at once. A positive adjustment adds capacity. A negative adjustment waits
for enough capacity to subtract its magnitude. A zero adjustment waits for
the selected value to reach zero. A blocked or failed batch leaves values
and undo adjustments as they were before the attempt. `SemaphoreNowait`
applies to an individual operation and produces `EAGAIN` if that operation
would wait. The namespace's operation limit can produce `E2BIG`. An index
outside the set returns `EFBIG` from a batch. Linux's batch record and waiter
counts support indices through 65535. Indexed value and PID controls accept
indices through the signed 32-bit maximum, subject to the set size.

`Operate` allows an unbounded kernel wait by default. `OperateTimed` waits
against a relative monotonic timeout and returns `EAGAIN` on expiry. A zero
timeout still allows a batch that can complete immediately. Linux can round
up the interval and delay wakeup until the caller is scheduled. A handled
signal can interrupt either method with `EINTR`. The caller decides whether
to retry. A wait can occupy an OS thread.

`SemaphoreUndo` records an inverse adjustment in the calling Linux task's
undo state. Go threads share this state by default. Entering an IPC namespace
with `namespace.Handle.Enter`, unsharing it with `namespace.Unshare(namespace.IPC)`,
or calling `unshare(CLONE_SYSVSEM)` detaches the calling thread from its
previous undo state. Linux applies accumulated adjustments when the last task
sharing the state exits or detaches, clamping each result to the semaphore
value range.

A locked goroutine that reserves capacity after IPC namespace entry can
release that capacity when its OS thread exits, even while the process keeps
running. Keep that thread alive for the reservation, or have a worker started
in the intended namespace own the reservation for its full lifetime. An
ordinary fork starts with fresh undo state. A child created with
`CLONE_SYSVSEM` shares the state, and exec preserves it. A successful
`SetValue` clears every pending undo adjustment for the selected semaphore.

These are cross-process capacity and coordination primitives. The caller
owns the protocol for publishing resources, releasing capacity, and handling
worker failure. See the [executable reservation example](../sysvipc/example_test.go)
and [Linux batch semantics](https://man7.org/linux/man-pages/man2/semop.2.html).

## Inspect and configure a semaphore set

`Stat` reports the set's key, count, owner and creator IDs, permission bits,
creation or last control change, and most recent successful batch or exit
undo time. The operation time starts at zero. `Value` reads a value from 0 through
32767. `SetValue` changes one value and can wake waiting batches. `LastPID`
reports the last operator recorded by Linux. `WaitingForIncrease` and
`WaitingForZero` count tasks blocked on the selected semaphore. Separate
indexed reads can observe different moments under concurrent activity.

The low nine permission bits apply independently of umask. Execute bits
have no access-control meaning. A batch containing only zero waits and the
inspection methods require read permission. Adjustments and `SetValue`
require alter permission, represented by the write bits. `Set` replaces the
owner UID, owner GID, and permissions in one operation. Apply these settings
in the same user namespace with both owner IDs mapped when retaining
ownership. Coordinate concurrent writers.

The semaphore API covers indexed values and observations, set metadata,
and removal. The bulk `GETALL` and `SETALL` commands take an unbounded pointer
whose length is determined by the set found by the kernel. The package omits
them along with namespace-wide information and enumeration commands. See
[Linux semaphore control](https://man7.org/linux/man-pages/man2/semctl.2.html).

## Create and attach shared memory

Use `NewSegment(key, size, permissions)` to create a zero-initialized segment
with a positive size in bytes. A nonzero key is exclusive on creation.
`OpenSegment(key)` looks it up while the key exists. Use `Private` for a fresh
segment without a lookup key. A supervisor can share its `SegmentID` with a
worker in the same IPC namespace. `SegmentFromID(id)` validates the sign and
builds an address without acquiring a kernel reference. ID zero can be valid.
Linux enforces the namespace's size and capacity limits.

Call `segment.Attach(sysvipc.ReadWrite)` to map shared bytes at an address
chosen by Linux. Call `segment.Attach(sysvipc.ReadOnly)` for a reader.
Both require read access and a writable attachment also requires write access.
A read-only attachment's `Bytes` still returns a Go byte slice. A write through
it can fault. The slice length and capacity match the exact segment size.
The runner's syscall policy must permit `shmctl(IPC_STAT)` to read that size
and `shmdt` to release the mapping, including during cleanup if size discovery
fails.
See the [executable attachment example](../sysvipc/example_test.go).

Write only byte data or offsets into the shared payload. Go pointers and
process-local addresses are forbidden. Coordinate publication and conflicting
access between workers with an application protocol, such as a semaphore or
pipe. Stop using every slice, subslice, or pointer from `Bytes` before calling
`Close`. Go reachability does not keep an explicitly closed attachment mapped.

## Inspect, detach, and remove shared memory

`Stat` requires read access and reports the exact size, current attachment
count, ownership, permissions, status flags, creator and last attach or detach
PIDs, and whole-second timestamps. The count includes separate attachments
in one process. The last attach and detach timestamps start at zero.
`SegmentMarkedForRemoval` and `SegmentLocked` reflect kernel status.

`Set` replaces the owner UID, owner GID, and the low nine mode bits together.
Creation ignores umask, and execute bits have no access-control meaning for
these operations. Read and apply settings in the same user namespace with the
owner IDs mapped when preserving ownership. Permission changes affect future
attaches and leave existing page permissions in place.

The creator, owner, or an appropriately privileged caller calls `Remove`.
Linux releases the key immediately and destroys a segment that has no
attachments. While attachments remain, `Stat` still works by ID subject to
permissions, and Linux permits another attach by ID. The final detach destroys
the marked segment. Coordinate ID publication and removal with peers, since
IDs can be reused over time. Ordinary process exit and exec detach existing
mappings. Linux can also remove segments automatically when the IPC namespace
enables `shm_rmid_forced`. A successful `Close` detaches only its mapping.
A failed `Close` leaves the attachment owned so cleanup can be retried. A
zero attachment returns nil from `Bytes` and `os.ErrInvalid` from `Close`. A
closed attachment returns nil from `Bytes` and `os.ErrClosed` from another
`Close`.

The shared memory API covers ordinary creation, lookup, metadata, attachment,
detachment, and removal. It excludes fixed-address placement, replacement
mappings, executable mappings, huge-page creation, `SHM_NORESERVE`, locking
controls, and namespace-wide limits and enumeration. [Linux 7.0 shared memory UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/shm.h), [Linux attachment semantics](https://man7.org/linux/man-pages/man2/shmat.2.html).

Run the examples and cross-process tests through the required private
namespace lane. See [IPC verification](verification.md#ipc-verification).
