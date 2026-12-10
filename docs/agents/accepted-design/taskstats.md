# Taskstats

Part of the [accepted-design index](../accepted-design.md).

The [taskstats guide](../../taskstats.md) describes exit subscriptions and
visibility. The caller selects CPUs and filters records by workload. Keep
task and thread-group records from one Netlink datagram together so callers
can choose the accounting scope. The workload's parent retains reaping
responsibility.

The kernel delivers exits to the registration socket's port ID in the
initial network namespace. Verify that namespace before registration.
Registration must receive a matching acknowledgement and retain any exits
that arrived before it. Keep the owned listener independent of the temporary
Generic Netlink discovery connection. Open the socket before subscribing so
the caller owns cleanup even when registration and rollback both lose their
acknowledgements. Keep the port bound until removal is acknowledged. Close
interrupts pending readers before consuming the control reply and remains
retryable if removal cannot be confirmed.

Decode the aligned basic-accounting prefix and allow later kernel fields.
Preserve the kernel's full unsigned microsecond counters. Check their range
only when a caller requests a Go duration.
Forward reported transport loss and retain the kernel's distinction between
TID and TGID aggregates. Per-CPU sequence counters cannot identify gaps for
a listener subscribed to several CPUs.
