# Performance counter design

Part of the [accepted-design index](../accepted-design.md). See the
[perf guide](../../perf.md) for usage and permissions.

## Private Linux bindings

`perf` uses the existing `x/sys/unix` open, attribute, read, and ioctl bindings.
The counting fields fit the original attribute prefix. For a size rejection,
retry once only if Linux reports a smaller valid size that retains every
requested field. Other errors, including a PMU-specific refusal, retain their
errno. The public API owns event specifications and resources. The package has
no dependency on the workload, scheduling, or mapping facilities.

## Fixed groups and raw readings

A group owns its leader and every sibling. Fixed membership provides a bounded
read size and keeps IDs in configuration order. It also avoids group mutation
racing reads or changing an existing inherited layout. A target can still fork
while the group opens, so the workload owner coordinates startup when using
inheritance. The group keeps its descriptors private. Siblings open enabled
so toggling the leader alone schedules them together, including when counting
resumes. Reset uses the group ioctl flag to clear every member's count.

Request counts, IDs, and both timing fields in each native record. Returning raw
values preserves the kernel observation when an event never schedules or the
caller needs to compute deltas before scaling. Counter reads produce typed
snapshots without a stream or polling contract.
