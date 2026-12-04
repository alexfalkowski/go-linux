# Handle missing pages with userfaultfd

Use `userfaultfd` to restore pages from a checkpoint into a [mapping](mmap.md).
For ordinary Go readers, populate each page with `Copy` or `Zero` before
giving them access. The executable [registration example](../userfaultfd/example_test.go)
copies a checkpoint page from a separate buffer and reads back its contents.

## Serve faults from a native worker

A Go resolver can serve pages on demand when a native worker accesses the
mapping inside a cgo call. The Go runtime can run garbage collection while that
worker waits in the kernel. A fault inside Go code can instead stall a
stop-the-world pause and the resolver needed to complete the fault. This can
happen even with a spare scheduler P or a resolver locked to an OS thread.

1. Create a private anonymous `mmap.Region` with read and write permissions.
   Leave pages untouched until they are registered. Use `os.Getpagesize()` to
   choose the registration offset and length.
2. Create a `userfaultfd.Handler` with `userfaultfd.New(0)`. Request
   `userfaultfd.ThreadID` for the faulting Linux thread ID and `ExactAddress`
   for the actual byte offset. By default, Linux reports a page-aligned
   offset and a zero thread ID. `Capabilities` reports features and operations
   the kernel offers. A feature in that snapshot may be disabled for this
   handler or outside the package's supported input flags.
3. Call `handler.Register(region, offset, length)` before starting workers.
   Each `ReadEvent` returns one record with a registration token, flags, and
   registration-relative offsets. Use `event.Registration` and
   `event.PageOffset` to resolve a base page. For a hugetlb mapping, round
   `event.Offset` down to the backing huge-page size and supply a whole
   number of huge pages to `Copy`.
4. Resolve with `registration.Copy` using bytes stored outside the registered
   ranges, or with `registration.Zero`. Check the byte count even on error.
   A collision after some pages were populated can return positive progress
   with `EAGAIN`. If `DontWake` was set, call `Wake` for the resolved range.
   A signal can cause a waiter to retry before `Wake`. Waking an unresolved
   access can cause a new fault.

The mapping must stay at the same address throughout registration. Coordinate
`Resize`, `Close`, protection changes, and advice that changes registered
pages. Keep the resolver, its stack, and its source data outside unresolved
mappings. A source slice must stay readable and unchanged throughout `Copy`.
Linux determines backing eligibility and reports allowed resolution operations
through `Registration.Operations`. The required suite exercises private
anonymous memory. Backing-specific alignment and restrictions still apply to
other Linux-supported mappings.

## Stop workers and release resources

`Unregister` removes one registration and lets its faulting threads retry
under normal mapping rules. `Close` releases the handler's descriptor. Linux
drops the remaining registrations and wakes their waiters when the last
reference to the userfaultfd is closed. A forked child can keep the parent's
faults pending until it closes its inherited descriptor, successfully execs,
or exits. If the child may keep running, unregister the ranges before closing
the handler. [userfaultfd(2)](https://man7.org/linux/man-pages/man2/userfaultfd.2.html)

The original caller still owns each mapping. Join its workers before unmapping
or resizing it. Retained events refer to their original token after unregister
and re-register.

`SetReadDeadline` bounds event reads, and handler close interrupts them.
The deadline does not interrupt page-resolution ioctls. Concurrent readers
compete for records. Reading an event neither reserves a page nor proves a
waiter still exists. Decide how to stop or release workers when a resolver
fails, then join them before releasing their mapping.

The package uses `UFFD_USER_MODE_ONLY`. The runner must permit that creation
syscall and the relevant ioctls. Kernel-mode fault capture, descriptor transfer,
write protection, minor faults, and fork/remap/remove/unmap events are outside
this API. Complete process checkpoint and restore can be composed with an
external engine. [Linux userfaultfd guide](https://docs.kernel.org/admin-guide/mm/userfaultfd.html)

See the [required verification profile](verification.md#userfaultfd-verification)
for runner setup.
