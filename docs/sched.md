# sched

`github.com/alexfalkowski/go-linux/v2/sched` inspects and sets Linux thread CPU
affinity. Use it to place a worker on permitted logical CPUs, for example when
dedicating a CPU to a synchronous polling loop. The package requires Linux
7.0+ and permission to use the affinity syscalls.
[Linux affinity manual](https://man7.org/linux/man-pages/man2/sched_setaffinity.2.html).

## Place a worker

Run the work on a dedicated goroutine. Call `runtime.LockOSThread` before any
related affinity operation and leave the goroutine locked until it exits, so
Go can retire the worker thread. Select CPUs from `sched.Affinity()` when
narrowing the calling thread's current set. Inside the dedicated goroutine,
the setup for a synchronous worker can look like this.

```go
runtime.LockOSThread() // Keep the worker locked until it exits.
allowed, err := sched.Affinity()
if err != nil {
    return err
}
cpu := allowed.CPUs()[0]
set, err := sched.NewCPUSet(cpu)
if err != nil {
    return err
}
if err := sched.SetAffinity(set); err != nil {
    return err
}
// Run the work synchronously on this goroutine.
```

The imports are `runtime` and `github.com/alexfalkowski/go-linux/v2/sched`.
[Executable examples](../sched/example_test.go).

Affinity is per OS thread. Existing sibling threads retain their own masks.
An OS thread or child process created by the affected thread can inherit its
mask. A new Go goroutine can run on any thread chosen by the Go runtime.

## Address a specific thread

`sched.CurrentThreadID()` reports the calling OS thread's numeric ID. Obtain it
from the locked worker before sharing it with a coordinator. On a positive
`sched.ThreadID`, call `Affinity` or `SetAffinity` to address that thread from
another goroutine. Work with the target's owner to keep it alive until the
operation returns. Linux can recycle the number after exit, and an ID is
interpreted in the caller's PID namespace.

## Interpret CPU sets and errors

`CPUSet` is immutable, with an empty zero value. `NewCPUSet` accepts logical CPU
IDs 0 through 65535 and folds duplicates. `CPUs` returns an independent sorted
slice. Copies of the set can be shared across goroutines.

Linux intersects a requested set with CPU availability and cpuset constraints.
Query again after setting affinity when the effective set matters. Both the
kernel constraints and another writer can change the result between operations.
A concurrent cpuset update can also make a set call fail after adjusting the
thread's affinity. The kernel's effective mask is authoritative.

Out-of-range CPU IDs and explicit thread IDs outside the positive signed
32-bit range match `os.ErrInvalid`. Syscall errors preserve their Linux errno.
An empty set or a request with no eligible CPU can return `EINVAL`. A missing
thread returns `ESRCH`. Setting another thread's affinity requires matching
credentials or applicable `CAP_SYS_NICE` and can return `EPERM`.
[Linux 7.0 scheduler implementation](https://github.com/torvalds/linux/blob/v7.0/kernel/sched/syscalls.c).

For hierarchy-wide CPU placement, configure the [cgroup cpuset controller](cgroup.md).
See the [design decisions](agents/accepted-design/sched.md) and
[verification guide](verification.md#affinity-verification).
