# Performance counters

Import `github.com/alexfalkowski/go-linux/v2/perf` to measure a bounded worker
or CPU interval with Linux performance events. Open a counter or a fixed group,
enable it around the work, then disable it and read a typed snapshot. The
caller owns the resource and closes it after the final read.

```go
runtime.LockOSThread()
defer runtime.UnlockOSThread()

flags := perf.ExcludeKernel | perf.ExcludeHypervisor
clock := perf.Config{Event: perf.Software(perf.TaskClock), Flags: flags}
faults := perf.Config{Event: perf.Software(perf.PageFaults), Flags: flags}
group, err := perf.OpenGroup(perf.CurrentThread(), clock, faults)
if err != nil {
    return err
}
defer group.Close()

if err := group.Enable(); err != nil {
    return err
}
runWorkerBatch()
if err := group.Disable(); err != nil {
    return err
}
reading, err := group.Read()
if err != nil {
    return err
}
fmt.Println(reading.Counts[0].Value, reading.Counts[1].Value)
```

The [executable example](../perf/example_test.go) measures the first write to
a fresh page. `perf.Open` measures one event with the same control sequence.
The first count includes time the thread spends in system calls. Linux's
`TaskClock` and `CPUClock` count time in both user and kernel mode even with
`ExcludeKernel` set. Domain filtering depends on the event.

## Target the workload

`perf.CurrentThread()` measures the OS thread that opens the event. Lock the Go
goroutine to that thread through the measurement. `perf.Thread(tid)` identifies
one numeric Linux thread in the caller's PID namespace. Coordinate the target's
lifetime to avoid reuse of its TID. Using a process ID measures the thread-group
leader. Use `target.OnCPU(cpu)` to count that thread only when it runs on the
selected CPU, or `perf.CPU(cpu)` to measure across all threads on a CPU.

Set `perf.Inherit` for a task event to include new descendant tasks. For a group,
use the flag on every event and let the target start descendants only after
group creation. An inherited group with different membership can cause `Read`
to return `ECHILD`.

## Interpret a snapshot

`Read` returns raw counts with event IDs, cumulative enabled time, and
cumulative running time. The times are unsigned nanoseconds. A group's counts
appear in the order supplied to `OpenGroup`, including the leader at index 0,
and share the leader's timing fields. `ID` and `IDs` query Linux's event IDs
independently of reading a snapshot. Counts remain unscaled. An event can spend
less time running than enabled when it shares PMU resources. A zero running
time precludes a multiplexing estimate.

`Enable` resumes counting. `Disable` retains values and timings. `Reset` clears
the kernel's current counts and preserves both timings. Linux can retain counts
already accumulated from exited inherited tasks. For a new independent interval,
use a fresh counter or take deltas between snapshots. Group operations control
all members through the leader. Use `Pinned` or `Exclusive` on the leader or a
standalone counter. A pinned event in a scheduling error state can report
`io.EOF` on read. A group opens as one owned resource. Failure closes any events
already created. Methods serialize access with `Close`. Callers coordinate the
full measurement sequence.

## Kernel prerequisites and scope

A software event such as `TaskClock` is the portable starting point.
Linux checks the target, measurement domains, `perf_event_paranoid`, capabilities,
and syscall restrictions. Whole-CPU measurements have separate permissions.
Errors retain their Linux errno. A hardware or raw event may fail on an absent
PMU even when software counters work. Use `Hardware` for generic hardware events
and `Raw` for a PMU-specific `PERF_TYPE_RAW` config word. Verify the raw encoding
on the intended CPU. The [perf security guide](https://docs.kernel.org/admin-guide/perf-security.html)
and [perf_event_open manual](https://man7.org/linux/man-pages/man2/perf_event_open.2.html)
describe Linux's access checks and event types.

The package covers counting and fixed groups. Sampling streams, auxiliary trace
buffers, cgroup-wide attachment, additional PMU config words, symbolization,
and BPF program loading are outside this interface. For live software checks,
see [perf verification](verification.md#perf-verification).
