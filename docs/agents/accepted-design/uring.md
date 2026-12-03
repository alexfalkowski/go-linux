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
outstanding requests to the requested depth, including unread completions,
puts an upper bound of one CQE per slot and avoids ring overflow for these
single-shot operations.

Each request duplicates the file under `RawConn.Control` and pins the buffer
until userspace observes its terminal CQE. Kernel addresses are invisible to
Go's collector. Pending pin holders have independent Go roots so abandoning
an open queue cannot cause the collector to release memory the kernel may
still access. Callers close queues explicitly to release those roots and
kernel resources.

Close drains using the same serialized completion path as Wait and can block
until the files complete. Closing the ring descriptor alone does not prove
quiescence for a Go buffer. An enter failure during the drain leaves the ring
available for retry and retains resources for the requests still outstanding.
After the drain, the first close consumes the descriptor and disables I/O.
The queue retains ownership of each mapping until its unmap succeeds, so a
retry releases only the resources still owned.
