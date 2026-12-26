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

## Semaphore sets and atomic batches

Use an immutable `SemaphoreSet` address with its own typed ID. Semaphore
indices belong to a set. Supervisor and worker processes can share the ID
within a private IPC namespace. The supervisor explicitly removes the
persistent kernel set and Linux wakes blocked operations with `EIDRM`.

[NewSemaphoreSetWithValues](../../../sysvipc/semaphore.go) keeps creation,
indexed initialization and failure cleanup on one OS thread in the same
IPC namespace. It uses the bounded indexed controls described below.
Callers coordinate access while a keyed set is being initialized. Only a
newly created set is removed on setup failure.

Use one native call per batch. The kernel owns operation order, all-or-none
application, contention, and undo state shared by Linux tasks. The timeout
is relative and monotonic, and each operation can independently request immediate
failure or exit undo. Preserve interruption and leave retry policy with the
caller. Set-wide settings and indexed control methods keep value changes,
read permissions, and explicit removal visible at the call site.

## Shared memory segments and attachments

An immutable `Segment` addresses a shared memory object within an IPC
namespace. Each successful `Attach` returns an `Attachment` that owns one
process mapping. Linux chooses the address. The view is limited to the exact
segment size, and all escaped views expire on a successful `Close`. Callers
coordinate the view lifetime and access to shared data. They exchange
pointer-free bytes and offsets so each process can map the segment at its own
address.

Keep removal explicit. Linux releases the key immediately, keeps live
attachments, and permits attachment by ID while a marked segment is still
attached. Detaching the final mapping destroys a marked segment. Read-only
attachments get kernel page protection. Settings changes apply to future
operations, and `Stat` preserves the mode's kernel status bits.

## Linux backend

Use direct `msgget`, `msgsnd`, `msgrcv`, and `msgctl` through the existing
`x/sys/unix` syscall numbers. The dependency provides `SysvIpcPerm` and the
supported architectures share the remaining native `msqid64_ds` layout. Keep
the missing queue ABI fields and flags private. An aligned native message
header followed by the payload satisfies the kernel's contiguous record
layout, including empty messages. A private receive buffer lets the API copy
only bytes from a successful syscall. This needs no cgo, additional
implementation dependency, or production helper process.

Use `semget`, `semop`, `semtimedop`, and `semctl` through the same dependency.
The private semaphore ABI combines `SysvIpcPerm` with the Linux 7.0 amd64
and arm64 `semid64_ds` layouts. amd64 has extra timestamp padding. The
batch record preserves Linux's signed adjustment and per-index flags.
`GETALL` and `SETALL` have no length argument. A separate `IPC_STAT` cannot
pin the object or its count across ID reuse, so indexed controls give the
kernel a bounded target on each call. Namespace-wide limits and enumeration
remain operator concerns. See [Linux 7.0 semaphores](https://github.com/torvalds/linux/blob/v7.0/ipc/sem.c).

Use the existing `x/sys/unix` shared memory operations and `SysvShmDesc` for
`shmget`, `shmat`, `shmdt`, and `shmctl`. The attachment binding obtains the
authoritative size with `IPC_STAT` while the attachment keeps the object live,
and detaches if that lookup fails. Pin the goroutine to one OS thread for the
pair of calls so both use the same IPC namespace. The owner detaches through
`shmdt`. Fixed-address, replacement, executable, huge-page creation, and
locking controls require additional address or allocation contracts and are
outside this API. [Linux 7.0 shared memory](https://github.com/torvalds/linux/blob/v7.0/ipc/shm.c).

The required IPC lane runs both queue suites, semaphore sets, and shared
memory in one specs invocation. Isolated children observe object cleanup
through procfs, check that operations are waiting before interrupting them,
and verify attachment lifetime across process exit and explicit detach.
[IPC verification](../../verification.md#ipc-verification).
