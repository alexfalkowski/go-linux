# eBPF design

Part of the [accepted-design index](../accepted-design.md). See the
[bpf guide](../../bpf.md) for calling contracts and runner requirements.

## Use Cilium for ELF and kernel loading

Cilium handles ELF relocations, BTF, program loading, and native descriptor
ownership. The selected [v0.22.0 release](https://github.com/cilium/ebpf/releases/tag/v0.22.0)
uses Go 1.25 and the Linux Go backend runs without cgo or native tools.
The vendored runtime uses the existing x/sys and x/sync dependencies.
Reimplementing ELF-to-kernel loading would duplicate those mechanisms and
require independently tracking kernel and object-format changes. The package
owns resource types, layout checks, verifier diagnostics, and links. It
rejects ELF pinning requests before loading resources.

Keep the upstream module pin and document its [loader limits](../../bpf.md#loader-limits).
This accepts Cilium's mount discovery and process-wide token ownership,
including when collection creation fails.
Patching the generated vendor tree would leave applications that import this
module on a different implementation from the one tested here.

Acquire named maps and programs by cloning their close-on-exec descriptors
under the collection lock. A shared pointer to a collection member would
tie independent callers to its close operation. Keep map keys and values
in the application's binary layout. Per-CPU operations check the complete
possible-CPU vector and delegate alignment padding to Cilium. A capacity
bound limits key traversal when concurrent deletion restarts the kernel cursor.

## Attach to the captured group

`bpf` depends on `cgroup` and borrows its directory through a module-private
handle, using the same representation pattern as namespace borrowing.
The call pins that file and serializes with program closure until Linux
creates a link. The Cilium pathname-based cgroup helper would reopen the
target and could address a different group after a path alias changes.
Use a Linux BPF link so the returned owner determines the attachment
lifetime. This avoids legacy attach/detach bookkeeping and leaves attachment
order and program policy with the application.

The Linux 7.0 [BPF UAPI](https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/bpf.h)
defines map operations, update modes, and link creation. The [cgroup hook
implementation](https://github.com/torvalds/linux/blob/v7.0/kernel/bpf/cgroup.c)
defines attachment scope and release.
