# 🔒 landlock

`github.com/alexfalkowski/go-linux/v7/landlock` builds and applies Linux access rulesets. The package targets the [supported Linux kernel](support.md) with Landlock enabled and permitted by existing security policy. It exposes [Landlock's filesystem, port, and IPC mechanisms](https://docs.kernel.org/userspace-api/landlock.html), without providing a complete sandbox or container runtime.

## Good for

Good for restricting a workload's filesystem access and TCP ports without requiring a privileged helper. [Landrun is a sandboxing tool built on Landlock](https://landlock.io/integrations/), illustrating how applications compose rules into a policy.

## Discover and build a policy

`ABI()` queries the running kernel without acquiring a resource or changing policy. ENOSYS means the syscall is absent; EOPNOTSUPP means Landlock is disabled. Existing seccomp/LSM policy can deny the query separately. Do not convert every error into an unsupported-feature result.

`New(Config)` creates an owned close-on-exec `*Ruleset`. Handled access rights are denied by default, then individual rules allow access to selected objects. A layer handling any filesystem right denies cross-directory linking and renaming unless it explicitly allows `Refer`. A network-only or scope-only layer leaves those operations alone. See [Landlock erratum 5](https://docs.kernel.org/userspace-api/landlock.html#erratum-5-denial-of-landlock-access-fs-refer-in-layered-domains). Zero Config is invalid; filesystem-only, network-only, and scope-only configurations are valid. No constructor or Add method restricts the caller.

For a policy that handles file reads/writes and TCP connections:

```go
ruleset, err := landlock.New(landlock.Config{
    HandledFS:  landlock.ReadFile | landlock.WriteFile,
    HandledNet: landlock.ConnectTCP,
})
if err != nil {
    return err
}
defer ruleset.Close()

if err := ruleset.AddPath("/srv/input", landlock.ReadFile); err != nil {
    return err
}
if err := ruleset.AddPort(443, landlock.ConnectTCP); err != nil {
    return err
}
```

The import is `github.com/alexfalkowski/go-linux/v7/landlock`. The file hierarchy must already exist. This illustrative policy denies opening files for writing and permits reads only beneath `/srv/input` once applied; a real application must allow its runtime and workload's required access. [Executable examples](../landlock/example_test.go) demonstrate construction and restriction in the test harness.

`AddPath` opens a temporary O_PATH handle, follows symlinks, and closes the handle on every outcome. Relative paths use the current directory. Rules refer to kernel objects rather than saved path strings: renaming an allowed object preserves its allowance, and replacing its old pathname does not inherit that allowance. Linux hierarchy and mount semantics still apply. For explicit lookup restrictions, open with the library's [`file.OpenAt`](file.md) and pass the standard file to `AddFile`; there is no raw descriptor API. `AddFile` pins the borrowed file against close/reuse during the syscall and leaves it open on success and failure. After success the kernel retains the rule independently, so the caller can close the input. Neither operation grants access broader than its mask or the ruleset's handled rights. Linux rejects directory-only rights on a nondirectory. Failed additions leave earlier rules intact; callers should finish and check the entire builder before applying it.

## Restrict namespace and capability use

With Landlock ABI 12, select the categories to restrict when creating the
ruleset. An empty list of rules denies every member of a selected category.
This example permits a worker to create a UTS namespace if it already holds
the required authority.

```go
rules, err := landlock.NewWithPermissions(landlock.Config{}, landlock.NamespaceUse|landlock.CapabilityUse)
if err != nil {
    return err
}
defer rules.Close()
if err := rules.AddNamespaces(namespace.UTS); err != nil {
    return err
}
if err := rules.AddCapabilities(capability.SysAdmin); err != nil {
    return err
}
```

Apply the ruleset with `Restrict` as described below. Namespace rules cover
creation, entry and acquiring namespace access. Capability rules limit the use
of existing privileges without changing capability sets. An operation subject
to both restrictions must satisfy both. Allowing `SysAdmin` preserves its
other uses too. Omit each category that should remain unrestricted.

To suppress audit records for specific denials, add quiet rules before
`Restrict`. For example, a worker that routinely probes IPC namespaces and
file ownership can suppress those two denials while keeping the rest visible.

```go
if err := rules.QuietNamespaceDenials(namespace.IPC); err != nil {
    return err
}
if err := rules.QuietCapabilityDenials(capability.Chown); err != nil {
    return err
}
```

Both methods require a nonempty selection in a handled category. They leave
access decisions and denial tracepoints unchanged. Only denials attributed
to this layer are affected. Allowed members have no denial to suppress.
Other denials follow the logging policy selected at restriction time.

## Apply with explicit thread scope

During development, restrict only a disposable subprocess. On its dedicated goroutine:

```go
runtime.LockOSThread() // Intentionally never unlocked, including after errors.
options := landlock.Options{
    Synchronization: landlock.AllThreads,
    Privileges:      landlock.SetNoNewPrivileges,
}
if err := ruleset.Restrict(options); err != nil {
    return err
}
// Continue policy-compatible work in this child.
```

This snippet also imports `runtime`. `AllThreads` uses kernel TSYNC. The kernel atomically applies the calling thread's resulting Landlock domain and logging configuration to all threads in its process. It also propagates no-new-privileges if set on the caller. There is no thread enumeration, runtime-private integration, or fallback to local enforcement.

**Coordinate sibling policies before TSYNC.** The kernel replaces divergent sibling Landlock domains with the caller's resulting domain; it does not intersect each sibling's existing policy with the new ruleset. Apply from the intended authoritative domain. Repeated applications on the calling thread still stack with that caller's existing restrictions and cannot relax them. Concurrent methods on one Ruleset serialize, but methods on different owners and application-wide policy transitions need caller coordination.

`CallingThread` covers only the calling OS thread and children subsequently created by that thread. It leaves existing sibling threads and existing separate processes unaffected. A goroutine launched after restriction can run on another unrestricted OS thread. Keep the goroutine locked until it exits, even after a failed Restrict or a recovered panic. A worker thread is destroyed when its locked goroutine exits; Go's startup thread may remain parked. Do not use `runtime.UnlockOSThread` to return a changed thread to unrelated work.

Descendants inherit the creating thread's policy across process creation and exec. Use ordinary `os/exec` synchronously on the locked goroutine when inheritance depends on that thread. Existing separate processes do not acquire a later policy, including with AllThreads. The package has no raw fork or process-start hook. Any restriction can prevent runtime I/O or other application progress, so successful kernel application alone does not establish that a policy is usable by the whole program.

`Privileges: landlock.SetNoNewPrivileges` requests that Restrict set the irreversible PR_SET_NO_NEW_PRIVS bit before enforcement. Restrict checks the Go options and the ruleset's lifetime before setting the bit. Once set, it remains set even if Linux rejects a restriction flag or denies enforcement. The default preserves the current state and requires the bit already set or effective CAP_SYS_ADMIN in the caller's user namespace.

`Restrict` snapshots the current rules into a new domain. Adding further rules changes future applications rather than an already applied domain. Repeated applications stack with at most 16 layers, subject to inherited layers; exhaustion returns E2BIG. Closing a Ruleset releases its descriptor and never undoes an applied policy. Inputs borrowed for rules remain separately owned. Nil/zero owners match `os.ErrInvalid`; valid operations after close and repeated close match `os.ErrClosed`. Do not copy a Ruleset after first use.

## Rights and limits

| Policy | Named rights | Minimum ABI |
| --- | --- | --- |
| File opens and directory operations | `Execute`, `WriteFile`, `ReadFile`, `ReadDir`, `RemoveDir`, `RemoveFile`, `MakeChar`, `MakeDir`, `MakeReg`, `MakeSock`, `MakeFIFO`, `MakeBlock`, `MakeSym` | 1 |
| Cross-directory links/renames | `Refer`, plus applicable source removal/destination creation rights | 2 |
| File truncation | `Truncate`, independently of `WriteFile` | 3 |
| TCP ports | `BindTCP`, `ConnectTCP` | 4 |
| Device ioctls, with Linux's common-ioctl exemptions | `IOCTLDev` | 5 |
| Domain-local IPC | `Scoped: AbstractUnixSocket`, `Signal` | 6 |
| Audit configuration | `LogSameExecOff`, `LogNewExecOn`, `LogSubdomainsOff` | 7 |
| All-thread synchronization | `AllThreads` | 8; Linux 7.0 |
| Pathname Unix socket resolution outside the domain | `ResolveUnix` | 9; Linux 7.1 |
| UDP ports | `BindUDP`, `ConnectSendUDP` | 10; Linux 7.2 |
| Namespace and capability use | `NamespaceUse`, `CapabilityUse` | 12, Linux 7.4 |

Select each right explicitly in the configuration. Linux receives all selected rights and rejects any that it cannot apply. Unknown bits and empty or out-of-policy rule masks match `os.ErrInvalid`. The package returns kernel errors with their original errno. See the [Linux 7.4 UAPI](https://github.com/torvalds/linux/blob/v7.4/include/uapi/linux/landlock.h) for the native rights and scopes.

Filesystem restrictions do not revoke already-open file access. Truncation/device-ioctl authority associated with an open file is established when it is opened. Read/write handling does not restrict metadata operations such as stat, chmod, or xattrs; mount topology and ptrace have additional kernel domain restrictions. Refer grants still obey Linux's source/destination and no-privilege-gain rules, including possible EXDEV. This interface does not implement a general syscall sandbox.

Port rules use host-order `uint16` values, apply to all IP addresses and IPv4/IPv6, and have no address filtering. Port zero allows requesting ephemeral binding, not every explicit port. BindTCP does not restrict automatic client port assignment. With UDP binding and sending both handled, automatic ephemeral assignment requires BindUDP on zero or an already-bound socket. TCP rights do not cover UDP; no network restriction is implied when HandledNet is zero.

Scopes have no exception rules. AbstractUnixSocket restricts connections to abstract servers outside the domain; pathname sockets are independent. Signal restricts signaling processes outside the domain, with a same-thread-group exception. ResolveUnix restricts pathname Unix connect and explicit-address sends to servers outside the domain; servers created in the same domain remain accessible. These mechanisms do not revoke existing connections or isolate every IPC mechanism.

Log flags preserve Linux defaults when zero. Audit delivery depends on host configuration; acceptance of flags does not guarantee records. Kernel errors preserve errno through `os.SyscallError`; path lookup errors also retain `os.PathError`. Inspect with `errors.Is`/`errors.As`, preserving policy denials, disabled-facility errors, resource exhaustion, and failed application as distinct outcomes.

See [design decisions](agents/accepted-design/landlock.md) and [verification](verification.md#landlock-verification).
