# 📬 POSIX message queues

Use `github.com/alexfalkowski/go-linux/v7/mqueue` to dispatch whole messages
between a supervisor and workers in the same Linux IPC namespace. Workers
receive higher priorities first, in insertion order within each priority.

```text
Sent first to last          Received first to last
routine A (1)               urgent B  (9)
urgent B  (9)               urgent C  (9)
urgent C  (9)               routine A (1)
```

This order assumes all three messages are queued before the worker receives.

## Create and share a queue

Have one process own the queue name. For example, the supervisor can choose a
unique name, limit the backlog, and let independently started workers open it.

```go
queue, err := mqueue.New(name, mqueue.CreateOptions{
    Limits:      mqueue.Limits{MaxMessages: 4, MessageSize: 256},
    Permissions: 0o600,
    Open:        mqueue.OpenOptions{Access: mqueue.WriteOnly, Blocking: mqueue.Nonblocking},
})
if err != nil {
    return err
}
```

Pass the same name to the worker. A queue name starts with `/` followed by a
single nonempty component, for example `/worker-jobs`. Linux applies its name
length limits. `New` returns `EEXIST` for a name already in use. `Open` requires
an existing queue, checks permissions and returns `ENOENT` when the name is
absent. `OpenOptions{}` selects read/write access and blocking operations.

```go
worker, err := mqueue.Open(name, mqueue.OpenOptions{Access: mqueue.ReadOnly})
if err != nil {
    return err
}
```

The creator supplies Unix permission bits. Linux applies its umask and enforces
namespace limits and per-user message-queue memory quota. A zero `Limits` value
uses the namespace's default capacity. A custom capacity requires two positive
values. An explicit zero `Permissions` grants no access through permission
bits on subsequent opens.

Linux can publish a new queue name before reporting a late file-open error.
On such a failure, `New` returns a nil handle and the kernel error. Reconcile
the name only when the caller controls it in that namespace.

## Send and receive whole messages

Call `queue.Send([]byte("rescan"), 9)` to enqueue a message. The worker can read
`worker.Attributes()` and allocate a buffer of `attributes.Limits.MessageSize`
bytes. `worker.Receive(buffer)` returns a count, a priority, and an error. Use
`buffer[:n]` for the received payload. Priority ranges from 0 through 32767.
A zero-length payload is a message with its own priority. Linux returns
`EMSGSIZE` for oversized sends or receive buffers smaller than the configured
message size. Those failures leave the queue contents intact.

An empty queue blocks receives and a full queue blocks sends in `Blocking`
mode. `Nonblocking` returns `EAGAIN` for those cases. Check errors with
`errors.Is` to preserve their native meaning, including `EINTR` on an interrupted
operation. Independent opens have independent blocking modes. `SetBlocking`
changes the handle's mode and returns its previous attributes atomically.

## Bound a native wait

Use `queue.SendTimed(payload, priority, time.Now().Add(budget))` or
`worker.ReceiveTimed(buffer, time.Now().Add(budget))`. Linux uses the supplied
absolute `CLOCK_REALTIME` timestamp, through its wall-clock seconds and
nanoseconds since the Unix epoch. Wall-clock changes can affect an admitted
wait. The timestamp does not set a Go I/O deadline or alter the handle's
blocking mode. A full or empty blocking queue returns `ETIMEDOUT` when the
wait expires. A nonblocking handle still returns `EAGAIN`. An operation that
can proceed immediately can succeed after the timestamp has passed. Use the
Unix epoch for an already expired valid timestamp. Linux rejects times before
the epoch.

## Observe readiness across queues

Use `worker.Register(poller, epoll.Readable)` to add a queue to an
[`epoll` poller](epoll.md). Readable means a message is queued. Writable means
the queue has space for a message. These conditions describe the queue even
when the registered handle's access mode does not allow the corresponding I/O.
`poller.Wait` uses a relative timeout independent of message I/O. Another worker
can consume readiness before your next operation, so use a nonblocking handle
or bound the native operation separately. Closing the poller interrupts its
waits. The registration owns a duplicate and continues to observe the original
queue after handle close or unlink. Close the registration or its poller to
release that reference.

## Observe a one-shot notification

Call `worker.Notify()` to arm Linux's socket-backed `SIGEV_THREAD` registration
and obtain an observer. Linux permits one registrant per queue across processes
and returns `EBUSY` while someone holds it. `observer.Wait()` returns
`MessageArrival` on the next transition from empty to nonempty. Already queued
messages and messages delivered directly to a blocked receiver do not trigger
it. To avoid missing a transition after a drain, rearm first, then receive on a
nonblocking handle until `EAGAIN`. Consult the observed messages independently
of the notification. Another receiver can consume them before you observe the
event.

Set `observer.SetReadDeadline` to bound observation through Go's poller.
Expiry matches `os.ErrDeadlineExceeded` and allows another wait. Closing the
observer interrupts its wait and releases its socket. Each observer reports
one event, after which `Wait` returns `io.EOF`.

Linux assigns the registration to the process. Use `worker.CancelNotification()`
to remove the process's current registration for that queue. A pending observer
then reports `NotificationRemoved`. Linux also removes the process's registration
when it closes any descriptor for that queue, including an epoll duplicate.
Coordinate cancellation, rearming, and descriptor closure across owners in the
same process. Unlink and observer closure leave the registration armed.
`ReserveNotification` uses `SIGEV_NONE` to claim the same one-shot slot without
an observer. The process can release the slot explicitly with `CancelNotification`.

## Release owners and remove the name

Close each handle when its process is finished. Arrange for the name owner to
call `mqueue.Unlink(name)` when future opens should stop, including during error
cleanup. Close and unlink can happen in either order. Open handles can continue
using the original queue after unlink, and its storage is reclaimed after the
last reference goes away. A subsequent create of the same name has a separate
queue and message backlog.

Methods are safe for concurrent use. Close rejects new operations and returns
while admitted calls finish. A blocked send or receive keeps its descriptor
until it returns. To release such a wait, have another owner receive or send
as appropriate. Keep namespace transitions on a dedicated OS thread when
creating, opening, or unlinking by name. Handles already acquired retain their
queue identity across a namespace change.

See the [coverage inventory](support.md#coverage-index) for notification mode
boundaries, the [isolated IPC checks](verification.md#ipc-verification) for
verification, and the [Linux message queue overview](https://man7.org/linux/man-pages/man7/mq_overview.7.html)
for kernel semantics.
