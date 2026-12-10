# Task exit accounting

Use `github.com/alexfalkowski/go-linux/v7/taskstats` to collect CPU time for
workloads that may start and finish between [procfs](procfs.md) samples.
Subscribe before launching the workload. Its parent still waits for and
reaps it.

## Subscribe and read

Choose an explicit set of logical CPUs on which the workloads may exit. This
example subscribes to the current thread's allowed CPUs. Run the monitor and
workload with matching CPU placement, or specify the workload's CPU set
directly.

```go
package main

import (
	"errors"
	"log"
	"os"
	"time"

	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/alexfalkowski/go-linux/v7/taskstats"
)

func main() {
	cpus, err := sched.Affinity()
	if err != nil {
		log.Fatal(err)
	}
	listener, err := taskstats.Open(cpus)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		for {
			err := listener.Close()
			if err == nil || errors.Is(err, os.ErrClosed) {
				return
			}
			log.Printf("taskstats cleanup: %v; retrying", err)
			time.Sleep(time.Second)
		}
	}()

	if err := listener.Subscribe(); err != nil {
		log.Print(err)
		return
	}

	if err := listener.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		log.Print(err)
		return
	}
	records, err := listener.ReadRecords()
	if err != nil {
		log.Print(err)
		return
	}
	for _, record := range records {
		if record.Kind == taskstats.Task {
			log.Printf("TID %d used %d µs user CPU and %d µs system CPU", record.ID, record.UserCPU, record.SystemCPU)
		}
	}
}
```

Each read preserves the records from one datagram. A `Task` record uses the
exiting thread's TID. A process that stays single-threaded reports its CPU
time in that record alone. When the last thread exits and Linux has group
accounting for the process, the same datagram also contains a `ThreadGroup`
record. Its TGID identifies the process, and its totals include threads that
exited on other CPUs. For process totals, use the group record when present
and the task record for a known single-threaded workload. Adding both records
counts the final thread's CPU time twice. [Kernel exit delivery](https://github.com/gregkh/linux/blob/v7.3.8/kernel/taskstats.c#L552-L639)

`UserCPU` and `SystemCPU` preserve the unsigned 64-bit microsecond counters.
Use `duration, ok := record.UserCPU.Duration()` when a Go duration is needed.
If `ok` is false, the microsecond count is still available. Thread-group
CPU totals can be zero on kernels before upstream Linux 7.2. [Kernel taskstats interface](https://docs.kernel.org/accounting/taskstats.html) · [Linux 7.2 accounting](https://github.com/torvalds/linux/blob/v7.2/kernel/taskstats.c)

## Requirements and loss

Run in the initial user, PID, and network namespaces with `CAP_NET_ADMIN` and
a kernel built with `CONFIG_TASKSTATS`. Listener creation uses procfs and the
`NS_GET_ID` ioctl to verify the opening thread's network namespace. An empty
CPU set or noninitial network namespace matches `os.ErrInvalid`. The kernel
can reject an unavailable CPU or a caller without sufficient privilege.
[Kernel registration and delivery](https://github.com/torvalds/linux/blob/v7.2/kernel/taskstats.c) · [Namespace UAPI](https://github.com/torvalds/linux/blob/v7.2/include/uapi/linux/nsfs.h)

Use `errors.Is` to detect queue loss (`syscall.ENOBUFS`), truncation
(`netlink.ErrTruncated`), or invalid records (`netlink.ErrMalformed`).
When a read reports loss, mark the affected interval as incomplete. The
kernel can drop exit records without reporting every gap. Limit subscriptions
to the CPUs you need and keep draining the listener under load.

A read deadline can be cleared with a zero time. Use one reader to preserve
receive order.

## Shutdown and recovery

`Open` gives the caller ownership before `Subscribe` sends the registration.
Always close an opened listener, including after a subscription error. If the
registration acknowledgement is lost, `Subscribe` requests removal and waits
for confirmation. A confirmed rollback allows another subscription attempt.

`Close` interrupts reads and waits up to five seconds for the kernel to
acknowledge removal. If removal fails or its acknowledgement is lost, the
listener retains its port and only `Close` can retry cleanup. Keep the
listener reachable, retain or restore the registration privileges, and retry.
Abrupt process exit or forced descriptor closure can leave a kernel
subscription behind and expose subsequent records if the port is reused.
