# 🧩 Resolve page faults with userfaultfd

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

```text
Native worker                Linux                     Go resolver
Access a missing page -----> Pause the access -------> ReadEvent
Resume the access <--------- Release the waiter <----- Copy or Zero
```

With `DontWake`, the resolver calls `Wake` on the resolved range to release the
waiter.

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
   with `EAGAIN`. A signal can cause a waiter to retry before `Wake`. Waking
   an unresolved access can cause a new fault.

Coordinate `Resize`, `Close`, protection changes, and advice with all users
of the affected views. Keep the resolver, its stack, and its source data
outside unresolved mappings. A source slice must stay readable and unchanged
throughout `Copy`. Linux determines backing eligibility and reports allowed
resolution operations through `Registration.Operations`.

## Track writes and map cached pages

- Call `RegisterWithModes` with `userfaultfd.WriteProtect` to monitor writes.
  `WriteProtect` marks a range. A fault with `FaultWriteProtected` can be
  resolved with `ClearWriteProtection` after recording or copying the old
  contents. With `DontWake`, call `Wake` when the writer can resume. A failed
  protection ioctl can leave part of its range changed.
- Request `WriteProtectUnpopulated` at `New` to mark unpopulated private
  anonymous pages too. With `Missing` also registered, a write to an
  unpopulated anonymous page reports a missing fault first. Shmem and
  hugetlb mark unpopulated pages by default. Request `WriteProtectShmemHugetlb`
  to require support for protection on those backings.
- Register a shmem or hugetlb range with `userfaultfd.Minor` to intercept
  accesses to backing pages already in the cache. Seed the backing outside
  the registered view, for example through `WriteAt` on the same memfd.
  Resolve `FaultMinor` with `Continue`. A successful call maps existing
  contents, and an error can include bytes mapped before the failure.
  [Executable shmem example](../userfaultfd/example_test.go).

Combine modes with `|` when the resolver handles multiple fault types. With
`WriteProtect` also registered, pass `ResolveWriteProtected` to `Copy` or
`Continue` to establish protection atomically with the new page-table entry.
An access that resumed after population can then report a write-protect fault.
For example, a write to a cached shmem page can first require `Continue` for
the minor fault and then `ClearWriteProtection` for the same offset.

Use `New` with the backing's required feature bits such as `MissingShmem`,
`MissingHugetlb`, `MinorShmem`, or `MinorHugetlb` to fail negotiation when
support is absent. The offered capabilities and each registration's operation
mask remain separate. Use the backing huge-page size for hugetlb ranges.
Before handing a minor-fault range to Go code, successfully unregister it.
`Continue` installs the current page-table entry. Memory reclaim can remove
that entry and a later read or write can fault again. To keep monitoring
active, let Go use a separate, unregistered mapping of the same backing, or
perform faulting accesses in a native worker. For private anonymous pages
registered in missing mode, populate them with `Copy` or `Zero` before Go
access, and clear write protection before Go writes. [Linux userfaultfd guide](https://docs.kernel.org/admin-guide/mm/userfaultfd.html)

## Track mapping changes

Request `RemapEvents`, `RemoveEvents`, or `UnmapEvents` at `New`. Combine
the bits for the events your resolver handles. Use `ReadNotification` to
receive a single stream of page faults and lifecycle events, and use one
reader when processing order matters. `Kind` selects the record payload.
`ReadEvent` remains the fault-only form and returns `EOPNOTSUPP` when you
enable fork or mapping events. [Executable notification example](../userfaultfd/example_test.go).

- `Remap` reports the source and destination virtual addresses and the source
  length. With `RemapEvents`, `mmap.Region.Resize` preserves the registration
  and its relative offsets across relocation. When growth extends a registered
  VMA, the registration reaching its old end covers the added pages. A move
  without `RemapEvents` retires the old registration.
- `Remove` reports a discard in progress, such as private anonymous `mmap.DontNeed`
  or hole punching with `mmap.Remove` on shared writable shmem. Check the
  operation's result before discarding saved contents. The registration
  stays active and later accesses can fault again. Use the backing and fault
  mode to decide how to resolve the next access.
- `Unmap` reports a removed virtual address interval. A shrink clips
  surviving registrations to the remaining pages. A fully unmapped
  registration matches `os.ErrClosed` on further control operations. A
  relocation can deliver both `Remap` and `Unmap` for its old address.

Run `Resize`, discard advice, or `Close` on a worker while a separate reader
drains notifications. One operation can wait for several records to be read.
During discard, the reader can register or unregister ranges between records.
Keep calls such as `Unregister` and `Copy` off the reader while their region
is resizing or closing. They wait for the layout change and target the
registration's surviving range. Creating, resizing, or closing other regions
in the same process can also block on the shared `x/sys/unix` mapping lock.

Linux can return `EAGAIN` from a resolution ioctl while a mapping change is
pending, even for another region on the same handler. Retain the fault and
drain the mapping notifications. Once the change finishes, retry the
unapplied bytes of `Copy`, `Zero`, or `Continue` on the surviving range.
Advance the offset and any copy source by the returned byte count.
[Linux 7.0 userfaultfd implementation](https://github.com/torvalds/linux/blob/v7.0/fs/userfaultfd.c).

A notification can cover multiple registrations. Wait for the worker's
result before using the affected memory and reacquire `Bytes` after resize.
Use backing huge-page multiples when resizing a registered hugetlb mapping.

## Serve faults in a forked process

Request `ForkEvents` when a checkpoint pager needs to handle faults after
a worker forks into a separate address space. Linux requires
`CAP_SYS_PTRACE` in the initial user namespace
to negotiate this feature. A caller without it receives `EPERM` from
`UFFDIO_API`, even with user-mode-only creation. Capability discovery can
report support before Linux checks the caller's authorization.
[Linux 7.0 negotiation](https://github.com/torvalds/linux/blob/v7.0/fs/userfaultfd.c).

Keep the parent reader running while the worker forks. A `Fork` notification
transfers ownership of its `Child` handler to the reader. Linux delivers one
child handler per inherited userfaultfd context. The child inherits that
context's registered VMAs and enabled features. The child and parent
have separate registrations, and their handles can be closed independently.
Private and shared mappings retain their usual Linux fork semantics. The
forked process may also hold an inherited copy of the original parent
descriptor, with the teardown implications described below.

Read the child's stream with `child.ReadNotification()`. Resolve a
`PageFault` through that child using `event.Fault.PageAddress` for base pages.
The event addresses belong to the child, so treat them as numbers for the
child's ioctls. Select the resolution using the fault flags and the backing
and modes used to register the inherited mapping. For `Copy`, supply bytes
from independent memory in the resolver process. Track any child remap,
discard, and unmap records in the child's stream, and close each owned
descendant delivered by a subsequent fork.
[Executable child copy example](../userfaultfd/fork_test.go).

Successful receipt means Linux has released the event on the fork path. The
record carries no process ID. Use the process's own synchronization to
identify it and learn when it has started or exited.
If descriptor adoption fails after a read, the library closes the delivered
descriptor and returns the error. A kernel read failure such as `EMFILE`
can leave the fork event queued. Correct the descriptor limit or usage before
reading again.

## Stop workers and release resources

`Unregister` removes one registration and lets its faulting threads retry
under normal mapping rules. If it returns a `UFFDIO_WAKE` error, the
registration has already been removed and an unread fault may still be queued.
The handler closes itself and retires all its registrations. Release any
inherited descriptor references before joining workers that are still waiting.
Use a new handler for subsequent registrations.

`Close` releases the handler's descriptor. Linux drops the remaining
registrations and wakes waiters when the last reference to the userfaultfd
is closed. A forked child can keep the parent's faults pending until it
closes its inherited descriptor, successfully execs, or exits. If the child
may keep running, unregister the ranges before closing the handler. [userfaultfd(2)](https://man7.org/linux/man-pages/man2/userfaultfd.2.html)

The original caller still owns each mapping. Join its workers before unmapping
or resizing it. Retained events refer to their original token after unregister
and re-register.

`SetReadDeadline` bounds event reads, and handler close interrupts them.
Mapping changes and page-resolution ioctls can outlast the read deadline.
Closing a child handler can wait for in-flight resolution ioctls.
Concurrent readers compete for records. Reading an event neither reserves
a page nor proves a waiter still exists. Decide how to stop or release
workers when a resolver fails, then join them before releasing their mapping.

The package uses `UFFD_USER_MODE_ONLY`. The runner must permit that creation
syscall and the relevant ioctls. The original handler registers mappings
owned by the Go caller. Child handlers resolve faults on inherited
registrations. Capability masks preserve kernel bits for features beyond the
typed API. Those include `UFFDIO_MOVE`, `UFFDIO_POISON`, `UFFD_FEATURE_SIGBUS`,
and asynchronous write protection. Kernel-mode fault capture, opening
`/dev/userfaultfd`, general descriptor transfer, and remote registration
management also remain outside the API. For complete process checkpoint and
restore, compose with an external engine. [Linux 7.0 userfaultfd UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/userfaultfd.h).

See the [required verification profile](verification.md#userfaultfd-verification)
for runner setup.
