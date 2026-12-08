# System V IPC

Use `github.com/alexfalkowski/go-linux/v2/sysvipc` for Linux System V message
queues. A supervisor can send typed jobs to independent processes that share
its IPC namespace. The worker can select a job type while other jobs stay
queued. Linux needs `CONFIG_SYSVIPC`, permission to call the System V queue
syscalls, and available queue capacity.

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

Run the examples and cross-process tests through the required private
namespace lane. See [IPC verification](verification.md#ipc-verification).
