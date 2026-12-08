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
