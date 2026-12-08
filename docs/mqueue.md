# POSIX message queues

Use `github.com/alexfalkowski/go-linux/v2/mqueue` to dispatch whole messages
between a supervisor and workers in the same Linux IPC namespace. A worker can
receive urgent work ahead of older routine messages. Messages at the same
priority arrive in insertion order.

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

This package covers named queues, native blocking and nonblocking message I/O,
and attribute inspection and changes. Timed I/O, readiness, and `mq_notify`
are outside this version's API. See the [isolated IPC checks](verification.md#ipc-verification)
and [Linux message queue overview](https://man7.org/linux/man-pages/man7/mq_overview.7.html).
