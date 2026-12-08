# POSIX message queue design decisions

Part of the [accepted-design index](../accepted-design.md).

See the [usage guide](../../mqueue.md) for worker setup and queue cleanup.

## Separate the queue name from an open handle

A supervisor creates its named queue with `New`, which requests exclusive
creation. Workers call `Open` with their own access and blocking modes. `Unlink`
operates on the name in the calling thread's IPC namespace. Existing handles
retain their original queue even if a new queue takes the same name. The caller
coordinates which process owns name cleanup.

Linux can create the name before its VFS open completes. A late open failure
returns the kernel error and no handle. Name cleanup requires caller ownership
because a name lookup after the failure can identify another process's queue.
[Linux 7.0 queue open path](https://github.com/torvalds/linux/blob/v7.0/ipc/mqueue.c),
[Linux 7.0 VFS open](https://github.com/torvalds/linux/blob/v7.0/fs/open.c).

## Preserve the Linux message and wait contracts

The package uses the existing `x/sys/unix` syscall numbers without another
dependency. The Linux calls take the name component without its POSIX leading
slash. `mq_attr` has eight native long slots. Untimed `Send` and `Receive`
call `mq_timedsend` and `mq_timedreceive` with a null timeout. They retain
message boundaries, the unsigned priority, and the caller-selected blocking
mode. Attribute snapshots and blocking-mode changes use `mq_getsetattr`.
[Linux 7.0 queue implementation](https://github.com/torvalds/linux/blob/v7.0/ipc/mqueue.c),
[Linux 7.0 queue ABI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/mqueue.h).

The owner counts admitted operations so `Close` can reject new operations and
return while an admitted operation waits. The last admitted operation releases
the descriptor. This pins its identity across descriptor-number reuse and
allows a different open owner to resolve the wait. Native blocking can occupy
an OS thread. The package uses explicit closes and performs each send or receive
once to preserve error and interruption behavior.

`SendTimed` and `ReceiveTimed` pass an absolute `CLOCK_REALTIME` timespec to
the same syscalls. `time.Time` supplies wall-clock seconds and nanoseconds.
Go's monotonic component has no effect. Linux controls the waits and decides
whether immediate I/O can proceed after expiry. Existing queue modes and native
errors apply. No per-handle Go I/O deadline is installed on the queue.

## Reuse epoll for readiness

The queue pins its descriptor while the explicit epoll set acquires its
close-on-exec duplicate. The queue and duplicate use native descriptors so a
nonblocking queue consumes one watch for each successful registration. This
keeps the original queue available to the poller after queue close or unlink.
The existing poller owns wait deadlines and interruption through its wake
descriptor. Linux reports queue depth and space independently of per-handle
access. No read is attempted to infer readiness.

## Preserve process-owned one-shot notification

`Notify` uses the kernel's `SIGEV_THREAD` Netlink delivery ABI. Linux writes a
single arrival or removal record to an unbound nonblocking socket. The Go
observer waits through runtime polling and owns only that socket. This keeps
observation deadlines and interruption independent of the native registration.
`ReserveNotification` uses `SIGEV_NONE` for silent, one-shot ownership.
[Linux 7.0 queue ABI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/mqueue.h),
[Linux 7.0 notification implementation](https://github.com/torvalds/linux/blob/v7.0/ipc/mqueue.c).

`CancelNotification` acts on the process's current registration on the queue.
Closing any queue descriptor in the process also removes it, including
closing an epoll registration's duplicate. Closing an observer releases the
socket without deregistering a potentially newer registration. The application
coordinates descriptor closure and rearming. `SIGEV_SIGNAL` requires a
process-directed signal and a disposition and delivery policy shared with
other Go and native threads. The queue API leaves that policy with the
application. Linux `mq_notify` rejects `SIGEV_THREAD_ID`.
