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
Write completion reports transfer progress. Call the file's `Sync` after the
relevant completions when the workload needs durability.

Both operations use a nonnegative byte offset independent of the file's
current position. Writes use Linux `RWF_NOAPPEND` to honor the requested
offset when the file was opened with `O_APPEND`. Regular files retain their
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

Depth is between 1 and 32768 and includes unread completions. Submit at
capacity returns `uring.ErrQueueFull`; Wait on an empty queue returns
`uring.ErrNoPending`. The zero value returns `os.ErrInvalid`. Operations on a
closed queue return `os.ErrClosed`.

Calls from multiple goroutines serialize, including while Wait is blocked.
Close drains outstanding operations and discards their unread results. If
waiting for the drain fails, Close retains the remaining resources and can be
retried. Once drained, the queue rejects new I/O. If unmapping fails, retry
Close to release the remaining mappings. Use Wait to collect operation errors
before closing. Close and Wait can block for as long as the underlying I/O takes.

Linux and the runner's seccomp policy must allow `io_uring_setup` and
`io_uring_enter`. See [verification](verification.md#io_uring-verification) for
the isolated profile and prerequisite probe. The package currently covers
single-shot positional I/O. Caller-controlled cancellation, registration,
deadlines, linked operations, and readiness integration are outside this API.
