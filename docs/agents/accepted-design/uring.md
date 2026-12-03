# io_uring design

Part of the [accepted-design index](../accepted-design.md).

A storage worker can submit independent page reads or writes on standard Go
files and dispatch terminal completions by request ID. The package depends on
Go and the existing x/sys syscall numbers. Its private layouts follow the
[Linux 7.0 UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/io_uring.h).
[liburing's setup and queue code](https://github.com/axboe/liburing/tree/master/src)
is the implementation reference for the shared mappings. The basic queue fits
a direct binding and needs no additional runtime or module dependency.

Each submission publishes one SQE and consumes it through `io_uring_enter`.
Single-entry submission makes ownership transfer explicit even when enter
fails. With SQ polling disabled, userspace can withdraw an SQE whose head
never advanced. One mutex serializes changes by Go callers, and atomic tail
publication and head consumption order access with the kernel. Limiting
outstanding I/O to the requested depth, including unread completions, and
reserving one cancellation slot fits within Linux's default CQ capacity of
twice the rounded SQ depth. Each request produces one CQE.

Each ordinary file request duplicates the file under `RawConn.Control` and
pins any buffers until userspace observes its terminal CQE. Kernel addresses
are invisible to Go's collector. Pending pin holders have independent Go
roots so abandoning an open queue cannot cause the collector to release
memory the kernel may still access. Callers close queues explicitly to
release those roots and kernel resources.

Scatter/gather requests build an x/sys iovec array from caller slices and pin
the array and each nonempty backing buffer through completion. This keeps
kernel-visible addresses stable without copying payloads or retaining
caller-owned slice headers. Whole-file sync uses the same descriptor ownership
and completion slots as ordinary file I/O. A caller orders standalone writes
and sync by checking write completions before submitting sync.

Close drains using the same completion path as Wait and can block
until the files complete. Closing the ring descriptor alone does not prove
quiescence for a Go buffer. An enter failure during the drain leaves the ring
available for retry and retains resources for the requests still outstanding.
After the drain, the first close consumes the descriptor and disables I/O.
The queue retains ownership of each mapping until its unmap succeeds, so a
retry releases only the resources still owned.

Storage workers can put repeatedly used files and page buffers into two
queue-owned tables. Positional fixed I/O takes indices into both tables.
The queue probes the fixed read and write opcodes on demand. The standard
submission path continues to work on runners that permit only setup and enter.

The kernel owns the fixed-file references. Go retains and pins each backing
slice separately from the kernel's page registration. Table mutation requires
all fixed completions to be consumed, so the queue can release a replaced
buffer immediately after Linux accepts the update without needing a second
retirement mechanism. Buffer updates commit only the reported prefix. File
updates leave slot occupancy with the kernel because Linux can clear a slot
before its replacement fails. Closing a drained queue drops all Go pins and
lets the kernel retire the registration tables with the ring context.

Cancellation uses a separate SQE and request ID so callers receive the kernel
outcome for both requests. The queue releases resources only when it consumes
the I/O's terminal CQE, which keeps a successful or refused cancellation from
changing buffer or file ownership. The completion consumer keeps the queue's
descriptor and mappings open while it waits in the kernel. The submission lock can
then admit a cancellation from another goroutine during Wait or Close while
preserving the serialization of ordinary I/O and table operations.
