# Performance event design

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

## Forward sampling rings

Ordinary sampling uses the x/sys attributes and metadata page directly.
`OpenRegisterSampler` adds the [Linux 7.4 SIMD fields](https://github.com/torvalds/linux/blob/v7.4/include/uapi/linux/perf_event.h)
after that attribute prefix. A shorter retry would discard requested registers.
The separate register configuration preserves existing `SamplingConfig`
literals. The decoder validates each register block after the callchain, and
`Record.Registers` returns views into the record's owned payload.

Each sampler owns
one standalone event and one writable forward mapping. The fixed configuration
determines each sample's layout, so decoding can proceed from the record and
the selected fields. Overwrite rings and AUX mappings have different ownership
and loss protocols.

Read the published head with a Go atomic load before copying record bytes.
After the copy, advance the tail with a Go atomic store so the producer may
reuse that space. Serializing consumers preserves tail order across reads.
Owned copies allow readers to retain records across consumption and close.
This follows the [Linux 7.0 UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/perf_event.h)
and the [kernel's acquire/release protocol](https://docs.kernel.org/userspace-api/perf_ring_buffer.html).

A one-byte wakeup watermark covers every appended record type. Go's runtime
poller waits on the perf descriptor while the ring head determines whether a
record can be read. Registration is checked before opening succeeds. Closing
the file interrupts runtime waits, and the sampler lock excludes access to
the mapping during teardown. An explicit CLOCK_MONOTONIC request gives sample
and throttle timestamps one clock domain. Attribute-size negotiation retains
the clock ID along with the base sampling fields.

The descriptor and mapping have independent lifetimes. A surviving mapping
keeps an enabled event sampling. Close therefore attempts to unmap first.
If that fails, it attempts to disable the event while it still owns the
descriptor. Close consumes the descriptor once. A retry releases the remaining
mapping without acting on a reused descriptor number.
