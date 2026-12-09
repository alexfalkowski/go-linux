//go:build linux

// Package cgroup provides owned handles to Linux cgroup v2 directories.
//
// Open an explicitly selected hierarchy root or delegated subtree with Open.
// New creates one child, Open opens one child, and Remove removes an empty
// child. Close releases only a local handle; it never removes groups, moves
// processes, undoes controller or freezer state, or terminates workloads.
// Handles are independent of the path used to acquire them. No descriptors
// or raw file operations are exposed.
//
// Controller enablement is explicit through SetControllers. The caller must
// arrange delegation, permissions, and any no-internal-process constraint;
// neither root privileges nor a systemd-created directory imply ownership.
// Operations preserve kernel errno, including unavailable-controller and
// delegation errors. Separate calls are not a transaction and have no rollback.
//
// The controller surface covers CPU bandwidth, weight, idle mode, and
// utilization clamps, memory and swap limits, memory protection, accounting and
// proactive reclaim, task limits, peaks and events, per-device I/O, cpuset
// placement, and HugeTLB, RDMA, miscellaneous resource, and device-memory limits and
// accounting. CPU, memory, I/O, and IRQ pressure snapshots are available when
// the kernel provides the corresponding files. WatchPressure adds threshold
// notifications for CPU, memory, and I/O.
// Start places a new os/exec command in the group at process creation.
// AddProcess migrates a whole process through cgroup.procs. Numeric PIDs can
// race with exit and reuse. The package leaves threaded subtree management,
// mounting, permission delegation, and systemd integration to the caller.
//
// Freeze and Thaw request a pause or resume of a workload subtree.
// FreezeRequested reads the group's local request, and Event.Frozen reports
// completion. Kill sends SIGKILL through cgroup.kill to the subtree. Use Events
// or WatchEvents to reconcile asynchronous changes.
//
// See the [cgroup v2 interface] and the package usage guide for prerequisites.
// Kernel configuration, enabled parent controllers, and delegated write
// permissions remain runtime requirements.
//
// [cgroup v2 interface]: https://docs.kernel.org/admin-guide/cgroup-v2.html
package cgroup
