# userfaultfd design decisions

Part of the [accepted-design index](../accepted-design.md).

See the [usage guide](../../userfaultfd.md) for paging, concurrency, and teardown.

## Keep handler and mapping lifetimes independent

A fault waiter still needs its mapping after unregister or handler close
allows it to retry. A handler borrows a range of an existing `mmap.Region`.
The caller keeps the address and protection stable and joins mapping users
before unmapping. Combining descriptor close and unmap would permit a waiter
released by close to access an unmapped address. `userfaultfd` depends on
`mmap` for the existing mapping owner. `mmap` keeps no fault-handler state.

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
