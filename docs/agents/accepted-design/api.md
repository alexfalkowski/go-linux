# API conventions

Part of the [accepted-design index](../accepted-design.md).

These conventions supplement the shared [Go conventions](../../../bin/skills/go-standards/references/conventions.md#user-facing-apis).
The [package guides](../../../README.md#-packages) and GoDoc describe usage.

## Standard-library boundary

Add Linux mechanisms beyond the standard library's ordinary I/O, process
startup, and resource management. Prefer the maintained `golang.org/x/sys/unix`
bindings for syscall numbers and ABI layouts. Shared internals need
demonstrated reuse by implemented facilities.

Use `New` to create, `Open` to acquire by identity, `Adopt` to consume
ownership, and `Close` to release a local resource. Preserve conventional
Go/Linux mask combinations such as `Flags: file.StatNoFollow | file.StatNoAutomount`.
Document zero options, reject unknown input bits and contradictory
combinations, and retain unknown output bits for inspection on newer kernels.

Apply the shared rules for named behavior choices to internal test helpers too.
Keep `bool` for predicates, observed state, and required interface signatures.
A mode can distinguish a preserved default from an explicit choice. The v2
migration directly replaces the original boolean selectors. See the
[caller migration](../../support.md#migrate-boolean-selectors) for the new expressions.

Facility owners keep descriptors and syscall plumbing private. Typed
operations perform borrowing, duplication, and polling internally. Exporting
`SyscallConn`, `Fd`, raw callbacks, or the underlying file (including through
embedding) would make those details caller responsibilities. The `file`
package adds individual operations by borrowing and returning standard files.

### GoDoc examples

Follow the shared [GoDoc guidance](../../../bin/skills/go-standards/references/conventions.md#documentation)
for executable examples. For a Linux state change, show the outcome or the
operation the kernel acknowledged.

Keep fixture-dependent examples alongside the documented symbol and put sample
output in an indented GoDoc block. Assert the output after the fixture sets up
privileges, workload, or isolation. For host-dependent values, document what
varies and check the fixture's actual values. The repository disables
`testableexamples` because an output directive would schedule those examples
in the ordinary test process. See [the lint configuration](../../../.golangci.yml).

## Ownership and lifetime

Creation and adoption return no resource on error and close every resource acquired or consumed. Callers arrange cleanup only after success. `Adopt` consumes its input even when validation fails, avoiding conditional ownership and caller error-path cleanup. Borrowing leaves inputs caller-owned on both success and failure. An operation failing on an existing owner does not transfer its cleanup responsibility.

Duplicate under lifetime protection when independent descriptor ownership is required. Duplicates still share open-file-description state, including status flags and offsets; changing that state can affect another owner. Never give two independent file owners the same live descriptor. Internal `RawConn.Control` calls pin borrowed descriptors against close/reuse; they do not make blocking syscalls cancelable.

Create descriptors atomically close-on-exec. Use explicit Close rather than relying on garbage collection, and never retry a Linux descriptor close after an error because its number may already have been reused. Closing a descriptor releases that reference; it does not necessarily undo the kernel effect that created or used it. Mappings, attached mounts, and process reaping have distinct lifetimes explained in their package guides.

Owned wrapper types are used through pointers and must not be copied after use. Their zero value owns nothing; error-returning operations report `os.ErrInvalid`, with view methods documented separately. Repeated close and valid operations after successful descriptor closure match `os.ErrClosed`. Document validation precedence and exceptional cleanup semantics per operation. Methods may be safe concurrently while sequences still require caller coordination.

## Interfaces, records, and clocks

Files support ordinary streams. Counters and timers preserve one native-endian
eight-byte record per read. Validate record sizes before generic file I/O,
which can otherwise treat empty buffers or partial writes as stream
operations. Typed helpers use `encoding/binary.NativeEndian` and return values
or counts. Readiness sets and process handles expose typed wait operations.

Use synchronous `iter.Seq2[Event, error]` sequences when a facility benefits from individual event iteration. Document read-ahead ownership, early exit and resumption, terminal errors, and concurrent-use limits. Keep scheduling, channel buffering, and session cancellation under caller ownership unless a concrete facility contract requires otherwise.

Use `time.Duration` for relative intervals and `time.Time` for Go I/O deadlines. Absolute Linux timer values carry their clock domain explicitly rather than borrowing Go's wall-clock or private monotonic representation. Keep kernel timer arming separate from the deadline that bounds reading its records.

## Blocking and errors

Counter and timer constructors require nonblocking descriptors and establish Go polling before returning. `os.NewFile` alone does not prove successful poller registration; a zero deadline probe checks the promised integration and failure closes the resource. Do not replace failed polling with blocking I/O or a hidden goroutine. Explicit kernel waits may occupy an OS thread. Add contexts or deadlines only when a real interruption mechanism can release the pending operation.

Preserve errno through `errors.Is` and `errors.As`, using standard error wrappers when they carry sufficient context. Input validation normally matches `os.ErrInvalid`; documented Linux-shaped validation may use errno directly. Do not collapse `EPERM`, `EINVAL`, or `ENOSYS` into a blanket unsupported-feature result. Structured errors are justified when callers need additional information, such as mount diagnostics; keep the primary failure distinguishable from secondary retrieval failures.

Do not emulate atomic kernel operations with multiple racy calls, silently weaken requested restrictions, or promise rollback after a syscall may have applied a change. Retry interruption only where repeating the operation preserves its contract.

## Compatibility

The v7 module is declared at the repository root with a `/v7` suffix, which
gives it a distinct import path from earlier major versions. Package names
still describe their facilities at the call site, such as `memfd.New`.
The [support guide](../../support.md#migrate-from-v2-to-v7) owns the
migration steps.

Starting with v7, align the Go module major with the major version of the
minimum supported Linux kernel. Use Go semantic versioning for library minor
and patch releases and keep the Linux 7.0 minimum throughout v7 so callers
can upgrade the library on the same kernel. Support later Linux 7.x point
releases and their patch updates. Raising the minimum to a new kernel major
requires a new Go import path and migration guidance for callers.

The support floor is Linux 7.0 and the Go version declared in [go.mod](../../../go.mod). Check selected operations against versioned Linux sources. Runner policy and filesystem support remain separate prerequisites. Newer optional features must preserve the floor. Preserve exported names, zero defaults, ownership, error matching, and blocking/close behavior as compatibility surfaces. Record necessary migrations with the affected usage documentation. See the [verification guide](../../verification.md) for runtime evidence and [verification limits](../../verification-limits.md) for gaps.
