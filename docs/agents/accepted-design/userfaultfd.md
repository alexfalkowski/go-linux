# userfaultfd design decisions

Part of the [accepted-design index](../accepted-design.md).

See the [usage guide](../../userfaultfd.md) for paging, concurrency, and teardown.

## Keep handler and mapping lifetimes independent

A fault waiter still needs its mapping after unregister or handler close
allows it to retry. A handler borrows a range of an existing `mmap.Region`.
The caller keeps each view stable until its users stop and joins them before
changing the layout. Combining descriptor close and unmap would permit a
waiter released by close to access an unmapped address. `userfaultfd` depends
on `mmap` for the existing mapping owner. The shared layout state tracks
address ranges independently of any handler or fault mode.

Each successful registration produces a distinct token. Control operations
serialize registration, resolution, and retirement so an in-flight copy finishes
before the range can be reused. A separate lock covers each nonblocking read
and token lookup and the publication or removal of tokens. A new token is
visible before Register returns and the caller starts workers. This keeps an
already-read event's identity stable and lets read deadlines expire while a
control ioctl is blocked.

Linux 7.0 wakes waiters during unregister only when the range includes
`Missing`. For other modes, wake the range after the kernel removes it and
before releasing the control lock. Waking earlier lets a worker fault again
on the old registration. Waking after unlocking could wake waiters on a new
registration at the same address. If the wake fails, an unread fault can
still name the old address. Retire all tokens under the control lock and
close the handler so that record cannot reach a replacement registration.
[Linux 7.0 unregister and wake](https://github.com/torvalds/linux/blob/v7.0/fs/userfaultfd.c#L1536-L1599).

A missing page accessed by Go code can hold a scheduler P through a
stop-the-world pause. A second goroutine or OS thread in the same runtime
cannot guarantee resolution. A continued shmem page can lose its page-table
entry to reclaim and fault again. Go readers use an unregistered view for
such mappings. On-demand tests perform the faulting access inside a native
call so garbage collection can finish while the worker waits. The public
package stays pure Go.

## Use the cooperative, user-mode syscall

Use `x/sys` syscall numbers and the Linux 7.0 ioctl payload layouts. An owned
handler with typed operations preserves feature negotiation, partial byte
progress, and mapping lifetime without requiring a dependency on a complete
checkpoint engine. Use Go polling with the nonblocking descriptor for reads.
Resolve synchronously, pinning Go copy-source memory only for the duration of
the ioctl because the kernel ABI represents its address as an integer. Reject
sources in ranges tracked by the same handler and require independent resolver
memory. [Linux 7.0 userfaultfd UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/userfaultfd.h).

## Preserve native fault modes and atomic resolution

Keep feature negotiation at handler creation and select fault modes per range.
The kernel reports features available to the handler and operations on each
range based on its modes and backing. A global capability snapshot alone
cannot answer which operation can resolve a given event. Keep `Register` as
the missing-page entry point so opt-in modes preserve existing callers.

Installing a page with write protection in the same ioctl prevents another
worker from writing between population and protection. Use the kernel's
atomic flag on copy and continue. Treat asynchronous dirty tracking as a
separate mechanism because it clears protection without delivering a fault.

## Keep notification reads independent of mapping operations

`ReadNotification` exposes the Linux stream in delivery order, including
mapping records that cover multiple registrations. A separate entry point
preserves the fault-only record and read contract. Linux releases a mapping
syscall as its record is consumed and can emit several records during one
syscall. A read can therefore report a move before the mapping owner can
publish its new view. [Linux 7.0 event completion](https://github.com/torvalds/linux/blob/v7.0/mm/mremap.c#L1609-L1625).

The mapping owner publishes registration bounds after a successful layout
change. An internal per-mapping lock serializes the change with range ioctls
so unregister can never submit the old address after a move. Registration
reads the current view under this lock alone. Discard advice holds the region
mutex while it waits for its notifications to be read. Resize and close take
the region mutex first, leaving the layout lock available to a reader that
changes registrations between discard records.

Before resizing or unmapping, the owner marks each range as changing under
its handler's read lock. This lets a reader finish identifying a consumed
fault even if another resolver has already released its worker. The owner
releases the read lock before the syscall so readers can consume the mapping
events it generates.
The previous address can already belong to another allocation while the
syscall waits. Copy reports a retryable error for a source overlapping those
uncertain bounds. Closing a handler can release a worker waiting for an unread
event. The same mapping owner and `x/sys` bindings cover both
cooperative paging and layout changes. No checkpoint-engine dependency is
needed to report and coordinate these kernel operations.

## Own the child address space separately

Linux creates a new context for each inherited userfaultfd registration
group. Reading the fork record installs its descriptor with the creation
flags inherited from the original context. Adopt it immediately through
the same poll registration path as a new handler. Closing it on poll setup
failure releases a child that could otherwise wait indefinitely. Negotiate
the fork feature through `UFFDIO_API` so Linux retains its
`CAP_SYS_PTRACE` authorization check.
[Linux 7.0 fork delivery](https://github.com/torvalds/linux/blob/v7.0/fs/userfaultfd.c).

Use a child owner with address-based resolution because parent
`Registration` tokens borrow local `mmap.Region` views and follow local
layout changes. The child can change layout independently, including
between fork completion and event handling. Reuse resolution ioctls on the
new descriptor and let the kernel validate inherited ranges. Descendant
forks transfer separate owners through the same record protocol.
