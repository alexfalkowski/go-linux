# System V IPC design

Part of the [accepted-design index](../accepted-design.md). See the
[usage guide](../../sysvipc.md) for caller contracts and examples.

## Queue identity and lifetime

Use typed keys for lookup and typed queue IDs for operations in the caller's
IPC namespace. A `Queue` is an immutable address. It can be passed across Go
components, and a peer in the same namespace can reconstruct it from the ID
without acquiring a kernel reference or proving read permission. The queue
persists across process exit. Removal is explicit and affects every user of
the ID, including operations already waiting in the kernel.

Use a typed selector for Linux's receive modes and expose waiting and
truncation as per-call choices. Keep the kernel's selection, size and
capacity checks and its interruption and removal errors. Use a single
`IPC_SET` with explicit replacement fields so callers can decide how to
coordinate concurrent settings writers. Leave scheduling, retries, and
cleanup order with the application.

## Linux backend

Use direct `msgget`, `msgsnd`, `msgrcv`, and `msgctl` through the existing
`x/sys/unix` syscall numbers. The dependency provides `SysvIpcPerm` and the
supported architectures share the remaining native `msqid64_ds` layout. Keep
the missing queue ABI fields and flags private. An aligned native message
header followed by the payload satisfies the kernel's contiguous record
layout, including empty messages. A private receive buffer lets the API copy
only bytes from a successful syscall. This needs no cgo, additional
implementation dependency, or production helper process.

The existing required IPC lane runs the POSIX and System V queues in one
specs invocation. Its isolated children observe queue cleanup through procfs
and verify admission to blocking syscalls before interrupting or removing a
queue. See [IPC verification](../../verification.md#ipc-verification) and
[Linux 7.0 message queues](https://github.com/torvalds/linux/blob/v7.0/ipc/msg.c).
