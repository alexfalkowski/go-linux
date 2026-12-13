![Gopher](assets/gopher.png?v=163x174)
[![CircleCI](https://circleci.com/gh/alexfalkowski/go-linux.svg?style=svg)](https://circleci.com/gh/alexfalkowski/go-linux)
[![codecov](https://codecov.io/gh/alexfalkowski/go-linux/graph/badge.svg)](https://codecov.io/gh/alexfalkowski/go-linux)
[![Go Reference](https://pkg.go.dev/badge/github.com/alexfalkowski/go-linux/v7.svg)](https://pkg.go.dev/github.com/alexfalkowski/go-linux/v7)
[![Stability: Active](https://masterminds.github.io/stability/active.svg)](https://masterminds.github.io/stability/active.html)

# go-linux

Linux APIs with idiomatic Go interfaces.

`github.com/alexfalkowski/go-linux/v7` provides focused Linux facilities that compose with standard Go interfaces. Use it for kernel features that ordinary file, network, and process APIs do not express. Continue using the standard library for ordinary Go I/O and process creation.

go-linux follows the latest stable Linux kernel on amd64 and arm64. See the [support policy](docs/support.md) for the current target and [verification guide](docs/verification.md) for tested environments. Use the Go version in [go.mod](go.mod).

## 💻 First use

Add the module to a Linux Go application:

```sh
go get github.com/alexfalkowski/go-linux/v7
```

Import the facility you need. For example, create a memory-backed file using ordinary Go I/O:

```go
//go:build linux

package main

import (
    "fmt"
    "os"

    "github.com/alexfalkowski/go-linux/v7/memfd"
)

func main() {
    file, err := memfd.New("hello", memfd.Options{})
    if err != nil {
        panic(err)
    }
    defer file.Close()

    if _, err := file.WriteString("hello, Linux\n"); err != nil {
        panic(err)
    }

    info, err := file.Stat()
    if err != nil {
        panic(err)
    }
    fmt.Fprintln(os.Stdout, info.Size()) // 13
}
```

Run `go mod tidy` after adding the import to record the dependency checksums.
See [memfd usage](docs/memfd.md) for seals and [executable examples](memfd/example_test.go) for shared mappings. The [support guide](docs/support.md) covers feature prerequisites, compatibility, omissions, and dependency licenses.

## 📦 Packages

Choose a package by what you want to build. The tool links illustrate practical uses of the underlying Linux facilities independently of this module. Each package guide explains the supported operations and prerequisites.

| Package | Good for | Real-world reference |
| --- | --- | --- |
| [capability](docs/capability.md) | Inspecting and reducing Linux thread privileges | [runc capability policy](https://github.com/opencontainers/runc/blob/main/THREAT_MODEL.md) |
| [cgroup](docs/cgroup.md) | Applying CPU, memory, task, and block I/O limits and placing workloads in a delegated v2 hierarchy | [systemd resource control](https://www.freedesktop.org/software/systemd/man/latest/systemd.resource-control.html) |
| [epoll](docs/epoll.md) | Waiting for multiple kernel I/O sources in an explicit event loop | [Redis readiness backend](https://github.com/redis/redis/blob/unstable/src/ae_epoll.c) |
| [eventfd](docs/eventfd.md) | Signaling workers or processes through a readiness loop | [QEMU device notifications](https://www.qemu.org/docs/master/devel/multi-process.html) |
| [fanotify](docs/fanotify.md) | Inspecting accessed files and answering permission requests | [ClamAV on-access scanning](https://docs.clamav.net/manual/OnAccess.html) |
| [file](docs/file.md) | Restricting path lookup, querying metadata and filesystem capacity, enabling and measuring fs-verity, protecting direct writes from tearing, renaming atomically, cloning file data with reflinks, allocating file ranges, setting access advice, synchronizing storage, and locking files or byte ranges | [GNU mv atomic exchanges](https://www.gnu.org/software/coreutils/manual/coreutils.html#mv-invocation) |
| [inotify](docs/inotify.md) | Watching directories for rebuilds, indexing, or cache invalidation | [Watchman file watching](https://meta.github.io/watchman/docs/install) |
| [keyring](docs/keyring.md) | Storing kernel credentials in a private worker session | [Linux kernel key retention](https://docs.kernel.org/security/keys/core.html) |
| [landlock](docs/landlock.md) | Restricting filesystem access and TCP ports without a privileged helper | [Landrun sandboxing](https://landlock.io/integrations/) |
| [memfd](docs/memfd.md) | Preparing memory-backed payloads with optional irreversible seals | [PipeWire media buffers](https://docs.pipewire.org/page_library.html) |
| [mmap](docs/mmap.md) | Reading files through memory mappings, sharing mapped regions, and locking mapped buffers in memory | [SQLite mapped reads](https://sqlite.org/mmap.html) |
| [mount](docs/mount.md) | Preparing and attaching filesystems and inspecting mount trees | [runc filesystem setup](https://github.com/opencontainers/runc/blob/main/THREAT_MODEL.md) |
| [mqueue](docs/mqueue.md) | Dispatching urgent and routine work to processes through named priority queues | [POSIX priority queues on Linux](https://man7.org/linux/man-pages/man7/mq_overview.7.html) |
| [namespace](docs/namespace.md) | Inspecting or entering isolated Linux resource views | [runc namespaces](https://github.com/opencontainers/runc/blob/main/THREAT_MODEL.md) |
| [netlink](docs/netlink.md) | Building kernel requests and discovering Generic Netlink families | [iw wireless configuration](https://wireless.docs.kernel.org/en/latest/en/users/documentation/iw.html) |
| [netlink/route](docs/netlink-route.md) | Inspecting and configuring interfaces, addresses, multipath routes, nexthop objects, neighbors, and policy rules | [iproute2 routing commands](https://github.com/iproute2/iproute2/blob/main/ip/iproute.c) |
| [netlink/sockdiag](docs/netlink-sockdiag.md) | Listing TCP endpoints, states, and queues in a network namespace | [Prometheus TCP collector](https://github.com/prometheus/node_exporter/blob/master/collector/tcpstat_linux.go) |
| [perf](docs/perf.md) | Counting and sampling CPU time, faults, and hardware events during a bounded workload | [Linux perf stat](https://github.com/torvalds/linux/blob/v7.0/tools/perf/Documentation/perf-stat.txt) |
| [pidfd](docs/pidfd.md) | Observing and signaling a stable process identity and duplicating open worker files | [systemd child monitoring](https://www.freedesktop.org/software/systemd/man/latest/sd_event_add_child.html) |
| [process](docs/process.md) | Adopting and reaping orphaned workers as a supervisor or PID namespace init | [Tini subreaping](https://github.com/krallin/tini#subreaping) |
| [procfs](docs/procfs.md) | Building process monitors and system statistics collectors | [htop process collection](https://github.com/htop-dev/htop/blob/main/linux/LinuxProcessTable.c) |
| [pty](docs/pty.md) | Attaching a pseudoterminal to a child and setting its window size | [runc terminal setup](https://github.com/opencontainers/runc/blob/main/docs/terminals.md#new-terminal) |
| [quota](docs/quota.md) | Measuring filesystem bytes and inodes charged to a project | [Kubernetes local storage measurement](https://kubernetes.io/docs/concepts/storage/ephemeral-storage/#ephemeral-storage-consumption-management) |
| [rlimit](docs/rlimit.md) | Inspecting and applying process resource limits before a worker starts its workload | [util-linux prlimit](https://github.com/util-linux/util-linux/blob/master/sys-utils/prlimit.c) |
| [sched](docs/sched.md) | Placing Linux worker threads on selected CPUs and setting CPU policy and block I/O priority | [util-linux taskset](https://github.com/util-linux/util-linux/blob/master/schedutils/taskset.c) |
| [seccomp](docs/seccomp.md) | Restricting the syscalls a workload may invoke | [runc syscall filters](https://github.com/opencontainers/runc/blob/main/THREAT_MODEL.md) |
| [socket](docs/socket.md) | UDP offload, Unix messages, open files, and credentials | [systemd service notifications](https://www.freedesktop.org/software/systemd/man/latest/sd_notify.html) |
| [sysfs](docs/sysfs.md) | Inspecting block devices and network-interface attributes | [lsblk device discovery](https://github.com/util-linux/util-linux/blob/master/lsblk-cmd/lsblk.8.adoc) |
| [sysvipc](docs/sysvipc.md) | Dispatching typed jobs, atomically reserving resources, and sharing mapped bytes across independent workers | [System V IPC on Linux](https://man7.org/linux/man-pages/man7/sysvipc.7.html) |
| [taskstats](docs/taskstats.md) | Collecting final CPU accounting for threads and processes on selected CPUs | [Linux taskstats](https://docs.kernel.org/accounting/taskstats.html) |
| [timerfd](docs/timerfd.md) | Scheduling readiness events against an explicit Linux clock | [systemd event timers](https://github.com/systemd/systemd/blob/main/src/libsystemd/sd-event/sd-event.c) |
| [uevent](docs/uevent.md) | Observing kernel device additions, removals, and changes | [udevadm monitor --kernel](https://www.freedesktop.org/software/systemd/man/latest/udevadm.html#udevadm%20monitor) |
| [uring](docs/uring.md) | Queuing positional and vectored I/O, segment allocation, and file sync in a storage worker | [liburing](https://github.com/axboe/liburing) |
| [userfaultfd](docs/userfaultfd.md) | Supplying contents on demand for mapped application data | [Linux userspace paging](https://docs.kernel.org/admin-guide/mm/userfaultfd.html) |
| [xattr](docs/xattr.md) | Preserving file metadata in backups and restores | [GNU tar extended attributes](https://www.gnu.org/software/tar/manual/html_node/Extended-File-Attributes.html) |

## 🚀 Setup

Use the Go version declared in [go.mod](go.mod).

Initialize the shared build tooling before using Make targets. Fetching the
submodule requires SSH access to GitHub:

```sh
git submodule sync && git submodule update --init
make dep
make help
```

The shared tooling uses `betteralign` and `golangci-lint` for linting,
`gotestsum` for tests, and `govulncheck` and Trivy for security checks. The CI
image supplies these tools; install them locally to run the corresponding
targets.

For contributions, follow [AGENTS.md](AGENTS.md) and the [API conventions](docs/agents/accepted-design/api.md). The [accepted-design index](docs/agents/accepted-design.md) links to package decisions and rationale. [Verification guidance](docs/verification.md) owns checks, profiles, reports, and runner requirements.
