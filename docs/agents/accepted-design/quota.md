# quota

Part of the [accepted-design index](../accepted-design.md).

Read an existing project's filesystem charge through one
`quotactl_fd(Q_GETQUOTA, PRJQUOTA)` call. The caller supplies a borrowed
file and a project ID. This avoids resolving a block-device path and includes
charges for open files after unlink, which a directory walk would miss.
Project assignment, quota configuration, and enforcement belong to the
operator.

The API returns the kernel's charged bytes and inode count. Linux applies
privilege and mount checks and may allocate bookkeeping for an unused ID.
Ext4 is the verified filesystem. Before documenting another filesystem's
support, confirm what its generic quota counters include and verify the
reported units against live accounting.

See the [usage guide](../../quota.md) and
[mount verification](../../verification.md#mount-verification).
