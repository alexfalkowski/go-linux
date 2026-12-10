# Device-event design

Part of the [accepted-design index](../accepted-design.md).

The kernel delivers NUL-delimited device records on `NETLINK_KOBJECT_UEVENT`
group 1. The `uevent` package uses `socket.Conn` for polling and descriptor
ownership. Its decoder handles the action/path header and property records
directly because `netlink.Listener` expects `nlmsghdr` framing. A fixed upper
bound keeps each receive allocation finite. The caller can set a smaller
bound and use `ErrTruncated` to detect discarded data.

Sender validation uses the port ID and group returned by `recvmsg`. Linux
can also rebroadcast events submitted by a process with `CAP_SYS_ADMIN` in
the network namespace's owning user namespace using the same sender address.
Treat a received event as a cue to inspect current device state. [Linux uevent
encoder and rebroadcast path](https://github.com/torvalds/linux/blob/v7.0/lib/kobject_uevent.c).

The kernel assigns sequence numbers before routing events into namespaces.
Preserve them as properties and use `ENOBUFS` as the explicit kernel queue-loss
signal. Each application owns its inventory and reconciliation policy. A
[sysfs](../../sysfs.md) scan answers current-state queries. A
[udev monitor](https://www.freedesktop.org/software/systemd/man/latest/udevadm.html#udevadm%20monitor)
can additionally provide events enriched by userspace rules.
