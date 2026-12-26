# 🧭 Support and compatibility

The library exposes Linux mechanisms through typed Go operations. The [package index](../README.md#-packages) links each facility's usage guide; those guides and GoDoc own detailed prerequisites, ownership, concurrency, errors, and omissions. [Verification](verification.md) records observed environments, and [verification limits](verification-limits.md) records missing execution evidence.

## Supported platforms

| Dimension | Support boundary |
| --- | --- |
| Operating system | Latest upstream stable patch, recorded in the [kernel pin](../internal/testenv/kernel). Repository Go files use the `linux` build constraint. |
| Native architectures | amd64 and arm64 |
| Go | Minimum Go 1.27.0, declared in [go.mod](../go.mod); CI uses the configured image's single toolchain |
| Implementation | Pure Go with maintained `golang.org/x/sys/unix` bindings and public runtime integration; no cgo or private runtime hooks |
| Runtime verification | Pinned-kernel guests for HugeTLB, Landlock and Linux 7.4 operations on both architectures. The full facility matrix runs on [CircleCI-managed host kernels](verification.md#track-the-stable-kernel). |

Upgrade the host or guest kernel when upgrading to a library release with a newer pin. Use the corresponding earlier library release if your deployment stays on an older kernel. The Go module path remains `github.com/alexfalkowski/go-linux/v7`. Kernel configuration, filesystem support, namespace ownership, seccomp/LSM policy, resource limits, and permissions remain separate requirements. No constructor promises that every operation will be permitted, and errors never silently select a weaker mechanism.

## Feature requirements

All rows assume the supported platform/toolchain and permission for the relevant syscalls. These are selection guidance; follow the linked guide for the operation's exact contract.

| Facility | Additional requirements |
| --- | --- |
| [memfd](memfd.md) | Memory-backed file creation/sealing permitted; sealing state can irreversibly forbid later operations |
| [mmap](mmap.md) | Readable source for file mappings, write permission for shared writable mappings, coordinated mapping/truncation lifetime, and sufficient `RLIMIT_MEMLOCK` or privilege for memory locking |
| [eventfd](eventfd.md), [timerfd](timerfd.md), [epoll](epoll.md) | Descriptor creation, polling, and duplication permitted; ordinary operations need no extra capabilities; timer clocks remain explicit |
| [pidfd](pidfd.md) | Process-handle operations permitted, with ptrace attach permission and applicable security policy for file duplication. Reaping requires an eligible child and one designated reaper. |
| [process](process.md) | Child-subreaper prctl and waitid permitted. A dedicated supervisor owns the eligible child wait set. |
| [pty](pty.md) | Accessible `/dev/ptmx`, a usable devpts instance with available terminal and descriptor capacity, and permitted terminal ioctls |
| [file](file.md) | Path access and filesystem support for the selected operation. Allocation requires a writable handle, and readahead requires a readable handle. |
| [xattr](xattr.md) | Filesystem and attribute-namespace support plus access to the selected object; system/security attributes can require privilege |
| [inotify](inotify.md) | Access to watched objects and available per-user watch/instance capacity; consumers must reconcile reported queue overflow |
| [fanotify](fanotify.md) | CONFIG_FANOTIFY and initial-user-namespace CAP_SYS_ADMIN for the supported classes; permission events also require CONFIG_FANOTIFY_ACCESS_PERMISSIONS |
| [mount](mount.md) | Modern mount API, filesystem support, applicable CAP_SYS_ADMIN, and an explicitly isolated/private mount namespace for mount mutations. `Fchroot` requires Linux 7.3 and CAP_SYS_CHROOT in the caller's user namespace. |
| [socket](socket.md) | Unix/Netlink message sockets permitted; protocol, multicast, and file-passing permissions apply; use standard `net` for TCP/UDP/streams |
| [netlink](netlink.md), [netlink/route](netlink-route.md) | Selected kernel protocol/family/groups available; routing mutations normally require CAP_NET_ADMIN in the applicable network namespace |
| [netlink/sockdiag](netlink-sockdiag.md) | Internet TCP socket diagnostics and the selected IP family available in the kernel, with the read-only Netlink exchange permitted by process policy |
| [uevent](uevent.md) | Kernel device-event netlink group available and permitted. Device visibility depends on the listener's opening network namespace. |
| [namespace](namespace.md) | Namespace kernel support, applicable authority/quotas, and permitted transitions; new user namespaces/mappings use standard Go child startup |
| [cgroup](cgroup.md) | A v2 hierarchy; mutations require an explicit writable delegation with the requested controllers enabled and correct topology |
| [sched](sched.md) | An eligible CPU for the requested affinity, applicable authority for priority, and kernel admission for deadline budgets |
| [rlimit](rlimit.md) | Target credentials or authority in its user namespace. Raising a hard limit requires initial-user-namespace CAP_SYS_RESOURCE. |
| [uring](uring.md) | An enabled io_uring facility, permitted setup and enter syscalls, and files supporting the requested operations. Fixed I/O, cancellation, and eventfd notifications need the register syscall. Fixed buffers also need sufficient locked memory. |
| [perf](perf.md) | A permitted `perf_event_open` under the runner's syscall policy and `perf_event_paranoid` setting. Hardware and raw events require a compatible PMU. |
| [userfaultfd](userfaultfd.md) | User-mode `userfaultfd` and its ioctls permitted by kernel configuration and runner policy. Linux determines mapping eligibility and available resolution operations. |
| [keyring](keyring.md) | `CONFIG_KEYS`, permitted `add_key`, `request_key`, and `keyctl` operations, key quota, and the relevant possession and permissions on the calling OS thread. |
| [mqueue](mqueue.md) | `CONFIG_POSIX_MQUEUE`, permitted message queue syscalls, the intended IPC namespace, and available queue capacity and per-user quota. |
| [sysvipc](sysvipc.md) | `CONFIG_SYSVIPC`, permitted System V IPC syscalls, the intended IPC namespace, and available IPC capacity. |
| [taskstats](taskstats.md) | `CONFIG_TASKSTATS`, procfs, `CAP_NET_ADMIN`, and the initial user, PID, and network namespaces. |
| [capability](capability.md) | Thread credential operations permitted; bounding-set drops require CAP_SETPCAP, and existing permitted/inheritable sets constrain transitions |
| [seccomp](seccomp.md) | Kernel filter support and either no-new-privileges or applicable CAP_SYS_ADMIN; policies must accommodate the workload and Go runtime |
| [landlock](landlock.md) | Landlock enabled and the ABI required by selected rights/synchronization; enforcement uses no-new-privileges or applicable authority |
| [procfs](procfs.md), [sysfs](sysfs.md) | Explicit trusted readable roots and access to requested entries; visibility need not be container-local or an atomic snapshot |

Use a dedicated locked goroutine and bounded subprocess where the package guide requires it for thread-local namespaces, credentials, or irreversible restrictions. Root or capability observations alone do not prove an operation works. The library never changes the shared host's clocks, creates a cgroup delegation, or supplies a complete sandbox automatically.

## Coverage index

This index describes the facilities against the selected storage, worker, and container scenarios. **Implemented** means the listed scenario has a callable contract. **Partial** identifies additional mechanisms outside the current API that could extend the scenario. The linked usage guides describe operations, accepted flags, returned fields, and omissions.

The comparison uses the [versioned Linux 7.0 UAPI](https://github.com/torvalds/linux/tree/v7.0/include/uapi/linux), its [memory definitions](https://github.com/torvalds/linux/blob/v7.0/include/uapi/asm-generic/mman-common.h), and the [v2 cgroup contract](https://docs.kernel.org/7.0/admin-guide/cgroup-v2.html), alongside the public APIs. It is a scope comparison; operation evidence and configuration-specific limits remain in the verification guides.

| Facility | Coverage | Current Linux-specific contribution and boundary |
| --- | --- | --- |
| [memfd](memfd.md) | Implemented | Anonymous files, all six named baseline seals, executable opt-in, and independently owned mappings; ordinary I/O uses Go file behavior. Huge-page creation and opaque-file passing are omitted. |
| [eventfd](eventfd.md) | Implemented | Accumulating/semaphore counters, record I/O, deadlines, and typed epoll registration. Go channels and mutexes remain the ordinary in-process choice. |
| [timerfd](timerfd.md) | Implemented | Relative/absolute timers on three explicit clocks, periodic counts, realtime cancellation, deadlines, and epoll registration. Wakeup/alarm clocks and tick injection are omitted. |
| [mmap](mmap.md) | Partial | Owned anonymous and file mappings with shared/private views, resizing, protection, synchronization, immediate and on-fault locks, page residency, and whole-region advice for reclamation, inheritance, dumps, population, huge pages, and guards. |
| [pidfd](pidfd.md) | Partial | Stable acquired process identity, signals, exit observation for one process or several through epoll, designated child reaping, and owned duplicates of open target files. Pidfd information and namespace ioctls remain outside this API. |
| [process](process.md) | Implemented | Process-wide child-subreaper controls and blocking or nonblocking wait-any for eligible children, including adopted descendants. Startup and signal handling use standard Go. |
| [pty](pty.md) | Implemented | Matched pseudoterminal descriptors, handle-based peer acquisition, and window-size changes. Standard Go owns process startup and I/O. |
| [mount](mount.md) | Partial | Filesystem configuration and reconfiguration, detached creation and recursive cloning with optional mount namespace exclusion, mount restrictions including `NoSymFollow`, atime, propagation, detached ID mapping, attachment, root switching, diagnostics, unmount, and discovery. Exclusive superblock creation, mount-beneath attachment, and changing an existing ID mapping remain outside this API. |
| [epoll](epoll.md) | Implemented | Owned registrations, identity-preserving readiness, level/edge/one-shot modes, bounded waits, and close interruption. Ordinary Go I/O retains runtime polling; signal-mask waits and power/exclusive controls are omitted. |
| [file](file.md) | Partial | Restricted openat2 lookup, unnamed temporary files and publication, direct and synchronous opening, statx metadata including direct-I/O alignment, subvolume identity and atomic-write limits, single-buffer torn-write-protected writes, atomic rename modes including whiteouts, range allocation, hole punching, zero-range, collapse, insert, reflink unsharing, write-zeroes, access advice, readahead, file data and filesystem synchronization, and advisory whole-file and POSIX/OFD byte-range locks on standard files. |
| [xattr](xattr.md) | Implemented | Handle/relative-path byte attributes, atomic create/replace, bounded reads, and visible-name enumeration. ACL, capability, and security-label interpretation remain external. |
| [inotify](inotify.md) | Implemented | Native watch conditions/options, complete-record decoding, rename cookies, explicit overflow, and synchronous iteration. Recursive watch management and reconciliation policy remain external. |
| [fanotify](fanotify.md) | Implemented | Descriptor notification/content groups, scoped marks, event-file inspection, allow/deny decisions, and bounded reading. FID/name, PIDFD, pre-content, and other reporting modes are omitted. |
| [socket](socket.md) | Implemented | Unix datagram/seqpacket messages, file transfer, credentials, thread pidfds, deadlines, and Netlink transport. Standard `net` owns ordinary stream/Internet networking. |
| [netlink](netlink.md) | Implemented | Framing, attributes, ACK diagnostics, matched requests/dumps, multicast/loss, and Generic Netlink family discovery. Family-specific policy and automatic resynchronization remain external. |
| [netlink/route](netlink-route.md) | Partial | Link, address, neighbor, route, nexthop, and rule observations and notifications. Inspect link multicast memberships and configure hardware pacing, dummy links, veth pairs, bridges and membership, namespace moves, selected addresses and routes, ordinary IPv4/IPv6 neighbors, policy rules, weighted inline routes, and shared nexthop objects. Resolve flows against kernel policy. Route metrics and encapsulation mutations and resilient group management remain outside the typed API. |
| [netlink/sockdiag](netlink-sockdiag.md) | Implemented | IPv4 and IPv6 TCP socket dumps filtered by state, with endpoints and receive and send queues. |
| [uevent](uevent.md) | Implemented | Kernel device-event multicast, action and property decoding, bounded reads, and explicit reporting of queue loss and truncation. |
| [namespace](namespace.md) | Implemented | Eight handle types, identity/hierarchy, adoption, and explicit supported thread transitions. New-user-namespace startup/mappings use Go child startup; hostname and time-offset mutation are omitted. |
| [cgroup](cgroup.md) | Implemented | Explicit delegated v2 handles, atomic command placement, process migration, CPU limits and utilization clamps, local CPU throttling, memory and swap controls and accounting, proactive memory reclaim, PIDs limits, peaks and events, block I/O controls and statistics, pressure snapshots, cpuset placement and partitions, HugeTLB, RDMA, misc, and device-memory controls and accounting, subtree freezing and kill, and event snapshots/watchers. The guide identifies controller-specific omissions and newer optional fields. |
| [sched](sched.md) | Partial | Dynamic CPU affinity, scheduling policies with nice, real-time priority, deadline budgets and utilization clamps, and thread or process-group block I/O priority. SCHED_EXT policy identity is observable. External BPF schedulers own its configuration. |
| [rlimit](rlimit.md) | Implemented | All 16 baseline resources, exact unsigned soft and hard limits, and atomic replacement with previous limits for the current process or a numeric PID. |
| [uring](uring.md) | Partial | Bounded owned io_uring queues with asynchronous positional and vectored I/O, whole-file sync, soft-linked operations, one-shot polls and timeouts, bounded waits, eventfd completion notifications, cancellation by request ID, close draining, fixed file and buffer tables, and extended DMA-BUF updates and I/O. |
| [perf](perf.md) | Partial | Owned software, hardware, and raw counters, fixed event groups, task and CPU targeting, count inheritance, raw counts with IDs and timing, and bounded forward sampling streams with loss, throttle and SIMD register records. |
| [userfaultfd](userfaultfd.md) | Partial | User-mode missing, synchronous write-protect, and minor faults on eligible caller-owned mappings. Resolve by copying, zeroing, continuing, clearing write protection, and waking. Opt in to remap, remove, unmap, and fork notifications, with an independent child handler for inherited registrations. Asynchronous write protection, poison and page-move resolution, and SIGBUS delivery remain outside this API. |
| [keyring](keyring.md) | Partial | Private sessions and nested rings, scoped lookup and creation, BPF and verity kernel keyring lookup, typed key identities, metadata and security labels, payload reads and updates, search, existing-key and helper-backed requests, destination policy, helper authorization and completion, link and unlink, atomic moves, clearing, deny-all link restrictions, permissions and ownership, expiry, revoke, invalidate, and kernel capability discovery. |
| [capability](capability.md) | Implemented | All 41 baseline capability masks, thread sets, bounding drops, and ambient controls. Go child credentials/ambient setup complement this; securebits and file-capability policy are omitted. |
| [seccomp](seccomp.md) | Partial | Native classic-BPF construction, ABI guards, selected actions, action discovery, thread/all-thread loading, and calling-thread notification listeners with optional pre-receipt restart, ID validation, synthetic or continue responses, and file injection with separate or atomic replies. |
| [landlock](landlock.md) | Implemented | Filesystem, pathname Unix socket, TCP and UDP port rights, scoped IPC policy, namespace and capability use with selective audit suppression, logging, and kernel all-thread restriction. Errata discovery is omitted. |
| [mqueue](mqueue.md) | Partial | Named queue ownership, attributes, prioritized whole-message I/O, absolute realtime timeouts, epoll readiness, and one-shot `SIGEV_THREAD` observation and `SIGEV_NONE` reservation. Process-signal delivery (`SIGEV_SIGNAL`) is outside the API. Linux `mq_notify` rejects `SIGEV_THREAD_ID`. |
| [sysvipc](sysvipc.md) | Implemented | System V message queues with typed selection, semaphore sets with indexed initialization from a slice, atomic timed batches and exit undo, and shared memory segments with writable or read-only attachments. All support ownership settings and explicit removal. The native semaphore controls `GETALL` and `SETALL`, fixed-address mappings, huge-page creation, and shared memory locking controls are excluded. |
| [taskstats](taskstats.md) | Implemented | CPU-selected exit subscriptions with typed task and thread-group records, deadlines, and loss reporting. |
| [procfs](procfs.md) | Implemented | Selected process, descriptor, mapping, mount, system CPU, and memory observations through a private Prometheus backend. Path views do not pin process identity or provide exhaustive procfs capture. |
| [sysfs](sysfs.md) | Implemented | Block/network discovery, selected typed identity fields, and bounded explicit attribute reads through a private Prometheus backend. No mutation or device-specific control. |

Routing uses the repository's Netlink transport. Controller operations use cgroup v2 files directly. The design notes record the [routing](agents/accepted-design/netlink-route.md) and [cgroup](agents/accepted-design/cgroup.md) backend choices.

### Compose storage and worker lifecycles

Use `os.File`/`os.Root` for ordinary storage, `ReadAt`/`WriteAt` for positioned I/O, `Truncate` for logical sizing, and `File.Sync` for its standard synchronization contract. Add `file` for restricted lookup, metadata, atomic rename, log preallocation, or sparse-range changes. Use `xattr` for byte metadata and `mmap` for mapped indexes or shared buffers. Call `Region.Sync` to wait for shared mapped data writeback. Database layout, transaction ordering, logging, and crash recovery belong to the application.

The [mapped database segment example](../file/example_test.go) allocates the file, writes a header through a shared mapping, synchronizes it, and reads the header from a newly opened file. A storage worker using [io_uring](uring.md#cancel-a-request) keeps its buffers and fixed resources live through request completions. During shutdown, cancel outstanding waits and collect the target and cancellation completions before unregistering fixed resources and closing the queue. The [worker cleanup scenario](../uring/poll_test.go) exercises that order.

Use `os/exec` to start workers, Go pipes/message sockets for coordination, and `pidfd.OpenProcess` for independent stable exit observation/signaling. Keep `Cmd.Wait` as the reaper for a managed command. A dedicated [process supervisor](process.md) can adopt descendants and collect their exits after separately managed startup children have been reaped. Process handles, counters, and timers can join epoll through typed registration. Closing a process handle ordinarily leaves the worker running. An adopted autokill pidfd follows its kernel termination policy when the last reference closes, which can happen when a registration or poller closes. Procfs/sysfs supply non-atomic observations. Use [sched](sched.md) for thread CPU placement. Mapping synchronization, restriction lifetimes, and removal of persistent kernel objects are independent of handle cleanup.

Measure a bounded unit of worker activity with a [perf event group](perf.md#target-the-workload). Enable the group just before the work, disable it immediately afterward, and interpret the counts with their time-enabled and time-running fields. For a cross-process data plane, exchange pointer-free bytes through [System V shared memory](sysvipc.md#create-and-attach-shared-memory) and coordinate access with a semaphore or pipe. Explicitly remove persistent IPC objects and have each worker release its own attachment. An attachment keeps a marked segment live until it detaches. [Measurement example](../perf/example_test.go), [cross-process attachment scenario](../sysvipc/segment_test.go).

The [write-ahead log rotation example](../file/example_test.go) holds a writer lock across rotation, reserves space without extending the log, synchronizes records, publishes the sealed segment, and synchronizes its directory. The [fresh-process replay scenario](../file/lifecycle_test.go) opens both segments by path after the writer closes and replays complete newline-delimited records in order. The sequence uses `file` and standard Go operations. The scenario verifies replay after ordinary shutdown. Power-loss recovery requires a crash test. See [fsync(2)](https://man7.org/linux/man-pages/man2/fsync.2.html) for the directory synchronization requirement.

### Compose a container lifecycle

The [combined lifecycle example](../cgroup/container_test.go) starts a Go
bootstrap as PID 1 with UID and GID mappings and places it directly in a
delegated cgroup. The supervisor moves a veth peer into the child's network
namespace and verifies a UDP datagram from the workload. The child activates a
prepared tmpfs root, detaches the old root, and runs the workload on a locked
thread after dropping its capabilities and applying Landlock. PID 1 reaps an
orphan started by the fixture before the pivot. The supervisor waits for PID 1
and verifies veth deletion before the caller removes the empty cgroup. Run the
example through [isolated cgroup verification](verification.md#cgroup-verification).

The example uses a trusted Go bootstrap, a synthetic rootfs, and a direct link
between two private networks. Capability and Landlock restrictions in this
example apply to the workload thread. A runtime launching a separate workload
must arrange credentials, restrictions, and descriptor closure before running
its executable.

Use ordinary Go startup attributes with the already configured workload leaf.
Keep `Cmd.Wait` with the supervisor and `process.Wait` with the bootstrap that
owns the orphaned children.

```go
cmd := exec.CommandContext(ctx, bootstrapPath)
cmd.SysProcAttr = &syscall.SysProcAttr{
    Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID |
        syscall.CLONE_NEWNS | syscall.CLONE_NEWNET,
    UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
    GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
}
if err := leaf.Start(cmd); err != nil {
    return err
}
// Coordinate network setup with the bootstrap before waiting for it.
```

| Stage | Existing contribution | Missing mechanism or external owner |
| --- | --- | --- |
| Prepare rootfs | Standard Go file operations, `file`, `xattr`, and detached `mount` trees | The application supplies image fetching and unpacking, filesystem formatting, and device policy. |
| Establish isolation | Standard `exec.Cmd.SysProcAttr` clone/unshare flags and UID/GID mappings; namespace handles/explicit entry | Use Go's pre-runtime child setup for new user namespaces. UTS identity/time-offset configuration is outside the current API; selecting a namespace alone does not configure it. |
| Activate root | Private propagation, mount attachment, `mount.PivotRoot`, and explicit old-root detachment | The application starts the isolated child, prepares the root tree and old-root directory, and controls working-directory changes and cleanup. |
| Place resources | Explicit cgroup delegation, limits, `Group.Start` for new commands, `AddProcess` for existing processes, and [resource limits](rlimit.md) | The runtime supplies the delegation, configures the leaf, and coordinates later migration or limit changes. A cooperating worker can apply its resource limits before starting work. |
| Connect networking | Standard `net` I/O, veth pairs, bridge membership, namespace moves, and typed address/route operations | IP allocation, DNS, forwarding policy, and NAT/firewalls are external. [Connect a workload to a bridge](netlink-route.md#connect-a-workload-to-a-bridge). |
| Set credentials/restrictions and exec | Standard child credentials/ambient setup, explicit capability operations, seccomp, and Landlock | Caller chooses order, executable, allowed resources, and policy. Go offers no general pre-exec Go callback; a reexecuted setup child must apply library operations before starting the workload. |
| Supervise and reap | `pidfd` signals and exit observation, `process` orphan adoption and wait-any reaping, standard `Cmd.Wait` and `os/signal` | The application chooses each child's reaper, handles signal forwarding, and owns restart policy. |
| Observe and tear down | Mount discovery, procfs/sysfs snapshots, cgroup events and recursive kill, explicit handle close, unmount, and empty-group removal | The application orders workload termination and reaping, attachment release, unmount, and object removal. |

NAT/firewall configuration should compose with [google/nftables](https://github.com/google/nftables) or the application's existing networking stack. Full checkpoint/restore should compose with CRIU and [go-criu](https://github.com/checkpoint-restore/go-criu). OCI runtime lifecycle, CNI plugins/IPAM, image distribution, cluster scheduling/reconciliation, security policy compilation, and general init policy remain **externally supplied**, without becoming dependencies of this module. Their integration needs separate actual workload evidence; a package inventory does not establish a working container runtime.

## Compatibility

The library follows [Go module compatibility and semantic versioning](https://go.dev/ref/mod#module-compat). Public package/import paths, exported names and types, documented zero values, flag/mode meanings, ownership, error matching, and blocking/close semantics are compatibility surfaces. New optional facilities may arrive in a minor version. Incompatible changes require a new major module path, subject to the ordinary Go compatibility exceptions for correcting security defects and clearly incorrect behavior.

Linux errno identity is preserved through `errors.Is`/`errors.As`; error text is diagnostic rather than a machine-readable format. Unknown kernel output values are preserved where documented. Successful ownership transfer and `Adopt` failure consumption remain explicit; borrowing leaves the original resource caller-owned. Closing a local handle is distinct from undoing a kernel effect. [API conventions](agents/accepted-design/api.md) define those shared design decisions.

Each release targets the stable Linux patch in its kernel pin on amd64 and arm64. Kernel pin updates use the existing Go module path. The minimum Go version may advance in a documented minor release. Check the release's kernel pin and `go.mod` before upgrading. Verification evidence applies to its recorded revision and environment.

Internal packages and implementation dependencies are outside the stable library API; callers must not depend on upstream procfs types leaking through project packages.

## Deliberate boundaries

Workload eBPF support for cgroup traffic accounting and process-event tracing is deferred until Go eBPF loaders are more stable. In particular, loader file descriptors must stay private when a supervisor loads programs and starts child processes concurrently.

Device-specific APIs, raw futex interfaces, direct signal management, a general profiler, a checkpoint engine, and a secret-management product are outside the library's scope. Use `os`, `net`, `time`, `sync`, and `os/exec` for their standard operations. Facility-specific omissions remain in their usage guides, and [verification limits](verification-limits.md) records source-reviewed paths without direct execution evidence.

Descriptors and syscall plumbing stay internal to facility owners; use concrete typed operations and standard Go resource interfaces where provided. Namespace, capability, seccomp, and Landlock mechanisms do not together imply a complete container runtime or security policy. Kernel and application guarantees must be evaluated for the actual operation and workload.

## Dependencies and licensing

The [device-memory test module](../test/fixtures/dmem/go_linux_dmem.c) carries a GPL-2.0 license. The [MIT license](../LICENSE) covers the remaining repository-owned code. After `make dep`, the current dependency license files are available at these checkout paths; `vendor/` is generated and is not committed:

| Module | Version | License files |
| --- | --- | --- |
| `github.com/prometheus/procfs` | v0.23.0 | Apache-2.0: `vendor/github.com/prometheus/procfs/LICENSE` and `NOTICE` |
| `golang.org/x/sys` | v0.50.0 | BSD-3-Clause: `vendor/golang.org/x/sys/LICENSE` |
| `golang.org/x/sync` | v0.24.0 | BSD-3-Clause: `vendor/golang.org/x/sync/LICENSE` |
| `github.com/stretchr/testify` | v1.12.1 | MIT: `vendor/github.com/stretchr/testify/LICENSE`; bundled BSD/ISC terms: `internal/difflib/LICENSE` and `internal/spew/LICENSE` within that directory |
| `go.yaml.in/yaml/v3` | v3.0.5 | File-specific MIT/Apache-2.0: `vendor/go.yaml.in/yaml/v3/LICENSE` and `NOTICE` |

`go.mod`, `go.sum`, and `vendor/modules.txt` own the resolved versions; preserve the applicable dependency licenses/notices when redistributing their source or binaries. The project MIT license does not replace dependency terms. `testify` and YAML serve the test harness; procfs/sysfs use the private Prometheus dependency, with `x/sys` supplying native bindings.
