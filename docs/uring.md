# 🔄 Asynchronous file I/O

Use `uring` to queue positional reads and writes, reserve space for log
segments, and sync regular files from a storage worker. Open files with the
standard library. Create a queue with `uring.New(depth)` and close it
explicitly. The [executable example](../uring/example_test.go) shows a write
and its completion.

This read uses a queue with no other outstanding requests.

```go
buffer := make([]byte, 4096)
if _, err := queue.SubmitReadAt(file, buffer, offset); err != nil {
    return err
}
completion, err := queue.Wait()
if err != nil {
    return err
}
if completion.Err != nil {
    return completion.Err
}
consume(buffer[:completion.N])
```

Match each completion to its buffer by request ID. Completions may arrive out
of submission order.

```text
Submissions                   Completions
SubmitReadAt A -> ID A        First Wait  -> ID B -> use buffer B
SubmitReadAt B -> ID B        Second Wait -> ID A -> use buffer A
```

Submit returns a nonzero ID after Linux accepts the request. Wait reports
queue errors separately from `Completion.Err`, which preserves the operation's
Linux errno and any error releasing the file reference. A successful short
transfer reports the actual byte count. Zero bytes can indicate end of file.
Write completion reports transfer progress. When the workload needs
durability, wait for the relevant writes and then sync the file.

Positional reads and writes use a nonnegative byte offset independent of
the file's current position. Writes use Linux `RWF_NOAPPEND` to honor the
requested offset when the file was opened with `O_APPEND`. Regular files retain their
underlying filesystem's I/O restrictions, including alignment for direct I/O.
When `O_DIRECT` uses a Go heap buffer or another private mapping, wait for
the I/O to complete before a fork that duplicates the address space. Workers
that must fork during direct I/O can use an aligned `MAP_SHARED` buffer and
keep its mapping alive through completion. [Linux open(2), O_DIRECT](https://man7.org/linux/man-pages/man2/open.2.html#NOTES)

The queue duplicates the file descriptor, so the caller may close the original
file after submission. The queue closes its duplicate when Wait consumes the
completion, when Close drains it, or when submission fails after duplication.
Closing the duplicate releases all POSIX record locks the process holds on
that inode, even while the original file remains open. A lock acquired with
`file.OFDLocks` survives that close while the caller keeps the original file
open. See [byte-range advisory locking](file.md#byte-range-advisory-locking).

Keep each buffer and its backing storage valid and exclusively available to
the request until its completion is returned or Close finishes draining.
For memory outside the Go heap, keep its owner open too. A failed single-request
submission returns zero and releases any file and buffer acquired for that attempt.

Queue depth is between 1 and 32768 and includes unread completions for I/O,
allocation, sync, timeout, and poll requests. Submit at capacity returns
`uring.ErrQueueFull`. Wait on an empty queue returns `uring.ErrNoPending`.
The zero value returns `os.ErrInvalid`. Operations on a closed queue return
`os.ErrClosed`.

Calls from multiple goroutines serialize, with cancellation able to submit
while Wait or Close is blocked.
Close drains outstanding operations and discards their unread results. If
waiting for the drain fails, Close retains the remaining resources and can be
retried. Once drained, the queue rejects new I/O. If unmapping fails, retry
Close to release the remaining mappings. Use Wait to collect operation errors
before closing. Close and Wait can block for as long as the underlying I/O takes.

## Scatter/gather I/O and file sync

A journal writer can pass a record's header and payload as separate buffers
to `SubmitWritevAt(file, buffers, offset)`. `SubmitReadvAt` reads into
successive buffers in the same order. Both take up to 1024 buffers with a
combined length from 1 through 2,147,483,647 bytes. Empty elements are
allowed. Linux may transfer fewer bytes than requested. The completion's
byte count covers the prefix across all buffers, including when it ends
partway through a buffer. The queue captures the slice headers on submission.
Keep the backing storage exclusively available to the request through
completion, including any external mappings.

Once the writes you need have completed successfully, call
`SubmitSync(file, uring.SyncAll)` for data and file metadata, or
`SubmitSync(file, uring.SyncData)` for data and the metadata needed to
retrieve it. Sync uses one ordinary queue slot and returns a completion
with a zero byte count. Check its `Err` for the kernel's outcome. Sync
operates on the whole file and leaves synchronization of its directory
entry to the caller. Requests submitted independently can execute in
any order. See the [journal write and sync example](../uring/example_test.go).

## File allocation

While a journal worker writes to the current segment, it can reserve blocks
for the next one with `queue.SubmitFallocate(segment, file.KeepSize, 0, 64*1024)`.
`file.KeepSize` preserves the segment's current size.
Wait for the allocation's completion before relying on the reservation.
Each allocation uses one queue slot and completes with a zero byte count.
Check `Completion.Err` for filesystem support, alignment, and file access
errors. The request preserves the file offset and keeps its own file
reference through completion. Coordinate overlapping range changes and I/O.
See [allocation modes and valid ranges](file.md#allocation-and-ranges).

To start a new segment in one submission, use `SubmitLinked` with
`uring.Fallocate(segment, file.KeepSize, 0, 64*1024)`, a write, and a sync.
On the supported kernel, a failed allocation cancels the dependent write
and sync. Older kernels missing the linked-allocation fix can execute both
operations after the failure. On those kernels, wait for a successful
standalone allocation before submitting the write. Check all completions
and sync the directory to persist a new segment's name.
[Journal segment example](../uring/example_test.go) ·
[Linux fix](https://github.com/gregkh/linux/commit/a3b8965deb899b7f23ddb221294cfc92fccfed14).

## Independent batches

A storage worker can submit several unrelated reads with
`queue.SubmitBatch(uring.ReadAt(file, first, 0), uring.ReadAt(file, second, 4096))`.
The batch uses one kernel submission. Operations can execute in any order,
and a short read, end of file, or failure leaves the other requests free to
complete. Vectored and fixed operations can use the same batch. Match each
completion to the operation by ID. See the [batch example](../uring/example_test.go).

The queue needs room for every operation, including space occupied by unread
completions. Validation or staging errors submit nothing. If Linux accepts
only a prefix, SubmitBatch returns its IDs in input order along with a
submission error. Collect those completions or drain them with Close before
reusing the associated buffers. Use `SubmitLinked` when one operation must
follow another or needs a link timeout.

## Linked operations

A journal worker can submit a write and its dependent sync together with
`queue.SubmitLinked(uring.WritevAt(file, record, offset), uring.Sync(file, uring.SyncData))`.
Linux executes the soft-linked operations in order. A failed operation or
short I/O transfer breaks the chain. It keeps its own byte count or error, and the
remaining operations report `ECANCELED`. Earlier writes may have taken
effect. Collect both the write and sync outcomes before reporting the
record durable. See the [linked journal example](../uring/example_test.go).

An I/O operation with a successor can request at most Linux's `MAX_RW_COUNT`
bytes, or 2,147,479,552 bytes on a system with 4 KiB pages. Split larger
transfers across operations. The queue rejects an oversized predecessor with
`os.ErrInvalid` before submitting the chain. This ensures that Linux checks
the full requested byte count when deciding whether to start the next operation.

Each operation occupies an ordinary queue slot and has its own ID and
completion. Keep its buffers and any external mapping available until its
terminal completion is consumed. The returned IDs follow submission order.
Read completions in kernel order and match them by ID. A link timeout has
its own completion and can finish before its target's completion is read.
Unrelated requests can complete between the linked operations.

An argument or staging error submits nothing. If Linux accepts only a
prefix, the call returns that prefix's IDs and a submission error. Linux can
execute the accepted requests with the links it received. Collect their
completions before deciding whether any remaining work can be resubmitted.

## Timeouts and bounded waits

Use `SubmitTimeout(delay, uring.Monotonic)` for a one-shot timeout request.
`SubmitTimeoutAt` uses a `uring.TimeoutInstant` in a named Linux clock domain.
Monotonic excludes suspend time. Boottime includes it. Realtime absolute
deadlines use Unix seconds and follow wall-clock changes. In time namespaces
with offsets, upstream Linux 7.0 interprets absolute Monotonic and Boottime
deadlines in the initial namespace. Kernels with the time-namespace fix
interpret them in the submitting task's namespace. Relative delays work
under either behavior. [Linux time-namespace fix](https://github.com/torvalds/linux/commit/9cc6bac1bebf8310d2950d1411a91479e86d69a1)

Expiry produces a completion with `Err` matching `ETIME`. `SubmitCancel(id)` can
stop a pending standalone timeout.

Place `uring.LinkTimeout(delay, clock)` or `uring.LinkTimeoutAt(instant)`
immediately after the operation you want to bound in `SubmitLinked`. Linux
arms it for that operation and reports `ECANCELED` for the timer when the
operation finishes first. Disarming the timer after a successful operation
allows the next link to run. If the timer expires, Linux attempts to cancel the
target. The timer reports `ETIME` or the cancellation race's errno. Collect
the target's result before reusing its buffer. A standalone `TimeoutAfter`
or `TimeoutAt` in a chain reports expiry as a failure and breaks subsequent
links.

Use `queue.WaitTimeout(delay)` to limit how long a consumer waits for a
completion after it acquires the queue's completion lock. A zero duration
checks for an available completion. Expiry returns `ETIME` as the method
error and leaves pending requests and their resources with the queue. A
submitted timer's expiry appears in `Completion.Err`. Draining on Close can
wait for pending timers, so cancel long-lived timers when finishing early.

## Fixed files and buffers

A storage worker that reuses a set of files and page buffers can install
them once with `queue.RegisterFiles(files)` and `queue.RegisterBuffers(buffers)`.
`SubmitReadFixedAt(fileSlot, bufferSlot, length, offset)` and
`SubmitWriteFixedAt(fileSlot, bufferSlot, length, offset)` use the first
`length` bytes of the selected buffer at the given file offset. Slot numbers
start at zero. The registered slice lengths determine the maximum transfer
sizes. Wait returns the same completion type as ordinary submissions. See
the [fixed write example](../uring/example_test.go).

Use `SubmitWritevFixedAt(fileSlot, bufferSlot, slices, offset)` to gather a
header and payload from discontiguous parts of one registered buffer.
`SubmitReadvFixedAt` scatters file bytes into the selected slices in vector
order. Every nonempty slice must fit wholly within the buffer registered at
`bufferSlot`. The request takes up to 1024 slices, skips empty slices, and
requires a total length from 1 byte through Linux's page-aligned `MAX_RW_COUNT`.
Wait reports the byte count across the slices, including short transfers.
`ReadvFixedAt` and `WritevFixedAt` describe the same operations for
independent batches and linked chains.
See the [fixed-vector journal example](../uring/example_test.go).

The file table owns separate kernel references. A caller may close a file
after registration. Register and update temporarily duplicate the supplied
files, and closing those duplicates has the POSIX record-lock effect
described above. The queue keeps Go buffers pinned while registered.
Exclusive access begins at each submission and ends when its completion is
consumed. The caller coordinates access to overlapping buffers.

For an external mapping, keep both the mapping and its backing pages stable
throughout registration, including between requests. For example,
`region.Advise(mmap.DontNeed)` on a private anonymous mapping can leave the
slice at the same address while later accesses use new pages. Fixed I/O still
uses the pages Linux pinned at registration. Before discarding pages, resizing,
or remapping, drain fixed completions and clear every affected slot or unregister
the buffer table. Register the current view before the next fixed submission.
Closing the queue also ends the registration.

Each queue has one table of each kind. A nil entry installs or clears an empty
slot. A read or write on an empty file slot reports `EBADF` in its completion.
`UpdateFiles` and `UpdateBuffers` replace consecutive slots. Check the
returned count even when the error is nil. Linux can stop after a prefix with
no error. On a short buffer update the remaining slots stay in place. A file
update may clear the first failing slot as part of replacing it. The update
and unregister methods return `EBUSY` while a fixed completion is outstanding.
Drain those completions before replacing or unregistering a table. Close
drains both forms of I/O and releases the tables.

Linux and the runner's seccomp policy must allow `io_uring_setup` and
`io_uring_enter`. Fixed I/O also requires `io_uring_register`, the probed
fixed read and write opcodes, and enough locked-memory allowance for the
buffer table. See [verification](verification.md#io_uring-verification) for
the isolated profile. Fixed-vector I/O probes `READV_FIXED` and `WRITEV_FIXED`
on first use and returns `EOPNOTSUPP` if the kernel lacks them.

## Register DMA buffers

For a block-device target, open the device with [`file.Direct`](file.md)
(`O_DIRECT`) and use a DMA-BUF smaller than 4 GiB. The [Linux 7.4 block
layer](https://github.com/torvalds/linux/blob/v7.4/block/fops.c#L1005-L1017)
rejects the import with `EINVAL` if either condition fails.

Reserve empty slots with `queue.RegisterBuffers([][]byte{nil})`. On Linux
7.4, update them with `queue.UpdateExtendedBuffers(0, []uring.Buffer{{DMABuf: dma, Target: target}})`.
Check both the error and the installed count. Linux can accept only a prefix.
A zero `Buffer` clears a slot and `Buffer{Data: data}` pins a Go slice using
the ordinary registered-buffer lifetime.

The caller owns both files. Linux retains the imported DMA-BUF and target.
Use the same open file description for `queue.SubmitReadDMABufAt(target, 0, length, offset)`
or `SubmitWriteDMABufAt`. The offset is on the target. Transfers start at byte
zero in the DMA buffer. Reopening the target creates a different description.
Coordinate access by other devices until the terminal completion and inspect
`Completion.Err`. DMA import requires a compatible exporter, target driver and
I/O alignment. Ordinary fixed-vector operations require a Go slice.

## Cancel a request

When a worker no longer needs a submitted operation, call
`queue.SubmitCancel(targetID)` with the nonzero ID from that queue. The
queue probes the Linux cancellation opcode on first use. This requires
`io_uring_register` as well as the ordinary submission syscalls.
A rejected submission returns zero and an error, with no completion to collect.

The queue reserves one slot for cancellation even when all I/O slots are
occupied. It returns `uring.ErrQueueFull` if the previous cancellation
completion is still unread. Use the returned cancellation ID and the original
target ID to dispatch their separate results from Wait. A successful
cancellation has a nil `Completion.Err`. Linux can report `ENOENT` when the
target has completed or is unknown, or `EALREADY` when the operation is
already running. Keep the target's resources available until its own
completion is consumed or Close finishes draining. A canceled target can
report `ECANCELED` in its completion. See the [cancellation example](../uring/example_test.go).

## Poll a file for readiness

Use `queue.SubmitPoll(reader, uring.Readable)` to wait for a file such as
a pipe to become readable while handling the result through the completion
queue. Linux runs the initial readiness check on a worker, so a slow file
poll callback can proceed independently of submission. Match the result by ID
and check `Completion.Err`, then call
`Completion.PollEvents()` to get the Linux event mask. `Completion.N` holds
that mask for poll requests. Linux also reports error and hangup conditions
regardless of the interest mask. A successful readiness result leaves the
source's data available for ordinary I/O. Its readiness may change before
that I/O starts. [Executable poll example](../uring/example_test.go).

Each poll is one-shot and occupies one ordinary slot until consumed. It
retains an independent file reference through completion, with the same
POSIX record-lock effect as file I/O. Resubmit to wait for another readiness
result. `WaitTimeout` bounds the consumer wait and leaves the request
pending on expiry. Use `SubmitCancel` before draining a pending poll for
shutdown, or submit `uring.Poll(reader, uring.Readable)` followed by
`uring.LinkTimeout(delay, uring.Monotonic)` to bound the request itself.
Closing the original file leaves the request active.

## Wake an event loop for completions

Create an [eventfd counter](eventfd.md) with `eventfd.New(0, eventfd.Default)`
and pass it to `queue.RegisterEventFD(counter)` before submitting work. The
counter can wake a goroutine through `ReadValue` or join an existing epoll
loop through `counter.Register(poller, epoll.Readable)`. Bound counter I/O
with its own deadline. [Executable notification example](../uring/example_test.go).

Read the counter before draining ready completions with `WaitTimeout(0)`.
Handle each result by request ID and stop draining on `ETIME` or
`uring.ErrNoPending`. A notification is a hint to check the completion queue.
Linux can coalesce notifications and the count can differ from the number of
completions. Reading the counter leaves completions queued, and collecting a
completion leaves the count available until read.

`RegisterEventFD` and `UnregisterEventFD` require `io_uring_register`. One
counter can be registered per queue. Linux returns `EBUSY` for a second
registration and `ENXIO` when asked to remove an absent registration.
Unregistering or closing the queue releases its kernel reference and leaves
the counter handle and its epoll registrations under their respective owners.
Closing the counter handle leaves the queue registration installed. Signals
already posted or in flight can still be observed after unregistering.

## Linux opcode coverage

The queue supports `READ`, `WRITE`, `READV`, `WRITEV`, `FALLOCATE`, `FSYNC`,
`READ_FIXED`, `WRITE_FIXED`, `READV_FIXED`, `WRITEV_FIXED`, `POLL_ADD`,
`TIMEOUT`, `LINK_TIMEOUT`, and `ASYNC_CANCEL` from the `IORING_OP_*`
enumeration. Each request produces
one terminal completion. Consuming it frees the queue slot and releases
resources held for that request. Multishot requests and zero-copy
sends can produce additional completions and need different capacity and
resource lifetimes. [Queue design](agents/accepted-design/uring.md).

Use standard Go APIs for ordinary file operations and TCP or UDP networking.
See the package guides for restricted path lookup, extended metadata, and
Unix and Netlink messages. [File](file.md) · [Socket](socket.md).

`SubmitCancel` handles cancellation by request ID. Fixed file updates use
the registration syscall. Poll updates and async-only eventfd notifications
remain outside the current API.

`New` configures the ring for this queue's submission and completion model.
Caller-selected setup flags, including kernel submission polling and I/O
polling, lie outside that contract. The registered-resource API covers fixed
file and buffer tables and completion eventfd registration. Provided buffer
rings, resource tags, ring restrictions, and registered-ring descriptors need
different lifetime and submission contracts. See the [Linux 7.0 UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/io_uring.h)
for the full set of submission opcodes, setup flags, and registration commands.
