# Accepted design

These area files record go-linux's decisions, tradeoffs, and support boundaries
and carry the same weight as [AGENTS.md](../../AGENTS.md). The shared
accepted-design workflow is in [bin/AGENTS.md](../../bin/AGENTS.md#downstream-repository-defaults).

- [API conventions](accepted-design/api.md) covers the standard-library boundary,
  descriptor ownership, record boundaries, clocks, errors, and compatibility.
- [capability](accepted-design/capability.md) covers typed masks, thread scope,
  and exec policy.
- [cgroup](accepted-design/cgroup.md) covers hierarchy ownership, controller
  operations, and event notification.
- [epoll](accepted-design/epoll.md) covers registration ownership, event
  identity, and poller shutdown.
- [eventfd](accepted-design/eventfd.md) covers counter records and Go polling.
- [fanotify](accepted-design/fanotify.md) covers reporting modes, event file
  ownership, decoding, and iteration.
- [file](accepted-design/file.md) covers operations on standard files, kernel
  operation fidelity, and metadata validity.
- [inotify](accepted-design/inotify.md) covers watch identity, queue records,
  and polling.
- [keyring](accepted-design/keyring.md) covers credential scope, typed key
  identities, link lifetime, and payload reads.
- [landlock](accepted-design/landlock.md) covers policy validation, ruleset
  lifetime, and thread scope.
- [memfd](accepted-design/memfd.md) covers the file wrapper and sealing defaults.
- [mmap](accepted-design/mmap.md) covers mapping ownership and slice lifetime.
- [mount](accepted-design/mount.md) covers configuration, attachment, cleanup,
  and filesystem diagnostics.
- [mqueue](accepted-design/mqueue.md) covers whole-message operations, priority,
  queue ownership, realtime timeouts, readiness, and notification delivery.
- [namespace](accepted-design/namespace.md) covers reference ownership, Go
  process creation, and thread retirement.
- [netlink](accepted-design/netlink.md) covers transport, request exchange,
  bounded reception, and recovery.
- [netlink/route](accepted-design/netlink-route.md) covers routing operations,
  observations, and request application.
- [perf](accepted-design/perf.md) covers attribute negotiation, fixed group
  ownership, and raw counter readings.
- [pidfd](accepted-design/pidfd.md) covers process identity, interruptible waits,
  and reaping.
- [process](accepted-design/process.md) covers process-wide orphan adoption and
  wait-any ownership.
- [procfs](accepted-design/procfs.md) covers dependency reuse, observation
  semantics, and data translation.
- [pty](accepted-design/pty.md) covers handle-based peer acquisition, descriptor
  ownership, and child attachment.
- [quota](accepted-design/quota.md) covers filesystem selection and project
  accounting.
- [rlimit](accepted-design/rlimit.md) covers process targeting, atomic updates,
  and Go child inheritance.
- [sched](accepted-design/sched.md) covers numeric thread identity, dynamic
  CPU affinity, CPU policy attributes, and block I/O priority.
- [seccomp](accepted-design/seccomp.md) covers filter scope, ABI guards, and
  partial application.
- [socket](accepted-design/socket.md) covers message I/O, polling, and ancillary
  resource ownership.
- [sysfs](accepted-design/sysfs.md) covers bounded discovery, attribute parsing,
  and observation semantics.
- [sysvipc](accepted-design/sysvipc.md) covers message selection, atomic
  semaphore batches, undo, and shared memory attachment lifetime.
- [taskstats](accepted-design/taskstats.md) covers exit subscription ownership,
  accounting scopes, and delivery loss.
- [timerfd](accepted-design/timerfd.md) covers clock domains, exceptional reads,
  and readiness lifetime.
- [uevent](accepted-design/uevent.md) covers device-event framing, sender
  identity, queue loss, and recovery.
- [uring](accepted-design/uring.md) covers queue ownership, memory ordering,
  and completion-based buffer lifetimes.
- [userfaultfd](accepted-design/userfaultfd.md) covers borrowed mapping
  lifetimes, registration identity, and cooperative fault resolution.
- [xattr](accepted-design/xattr.md) covers borrowed files, the Linux baseline
  interface, and bounded observations.
