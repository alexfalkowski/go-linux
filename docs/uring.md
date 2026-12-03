# Asynchronous file I/O

Use `uring` to keep several positional reads or writes outstanding on regular
files from a storage worker. Open files with the standard library. Create a
queue with `uring.New(depth)` and close it explicitly. The [executable
example](../uring/example_test.go) shows a write and its completion.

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

Submit returns a nonzero request ID after Linux accepts the submission. The
completion may arrive in any order relative to other requests. With multiple
requests outstanding, use each completion's ID to select the request and its
buffer before handling the byte count or error. Wait returns a
queue error separately from `Completion.Err`, which preserves the operation's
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
For memory outside the Go heap, keep its owner open too. A failed submission
returns zero and releases any file and buffer acquired for that attempt.

I/O depth is between 1 and 32768 and includes unread I/O completions. Submit at
capacity returns `uring.ErrQueueFull`. Wait on an empty queue returns
`uring.ErrNoPending`. The zero value returns `os.ErrInvalid`. Operations on a
closed queue return `os.ErrClosed`.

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

## Fixed files and buffers

A storage worker that reuses a set of files and page buffers can install
them once with `queue.RegisterFiles(files)` and `queue.RegisterBuffers(buffers)`.
`SubmitReadFixedAt(fileSlot, bufferSlot, length, offset)` and
`SubmitWriteFixedAt(fileSlot, bufferSlot, length, offset)` use the first
`length` bytes of the selected buffer at the given file offset. Slot numbers
start at zero. The registered slice lengths determine the maximum transfer
sizes. Wait returns the same completion type as ordinary submissions. See
the [fixed write example](../uring/example_test.go).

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
the isolated profile.

## Cancel a request

When a worker no longer needs a submitted read or write, call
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
