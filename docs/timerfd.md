# ⏲️ timerfd

`github.com/alexfalkowski/go-linux/v7/timerfd` creates Linux timers whose descriptors deliver expiration counts. It requires the [supported Linux kernel](support.md), the Go version in `go.mod`, and permitted timerfd, clock-query, and polling operations. Ordinary use needs no extra capabilities. Use `time.Timer` or `time.Ticker` when no kernel descriptor or Linux clock selection is needed.

See [verification guidance](verification.md) for runner requirements and verified environments, and [verification limits](verification-limits.md) for missing execution evidence.

## Good for

Good for timers that must participate in an explicit readiness loop or use a specific Linux clock, such as boottime. [systemd's event loop uses timerfd](https://github.com/systemd/systemd/blob/main/src/libsystemd/sd-event/sd-event.c) to schedule timer events.

## Arm and consume a timer

Import `github.com/alexfalkowski/go-linux/v7/timerfd`. Use `NewAfter` to start a relative timer and a read deadline to bound waiting. The [executable examples](../timerfd/example_test.go) demonstrate relative arming and absolute clock selection.

```go
timer, err := timerfd.NewAfter(timerfd.Monotonic, 10*time.Millisecond, 0)
if err != nil {
    return err
}
defer timer.Close()

if err := timer.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
    return err
}
expirations, err := timer.ReadExpirations() // 1 for this one-shot.
```

This snippet belongs inside an error-returning function and also imports `time`. Use `New(clock)` for a disarmed timer if you need to register it before calling `SetAfter(initial, interval)`. Both `NewAfter` and `NewAt` close the timer if the initial schedule fails. A zero interval selects a one-shot. A positive interval repeats after the first expiration. A delayed reader receives accumulated expirations, rather than one notification per read. Reading consumes the count; competing readers do not each receive a copy.

Setters return the previous `State` from the same kernel operation. `State()` inspects the current `Remaining` and `Interval`, both `time.Duration` values. Remaining time is always relative, even for an absolute timer. An expired one-shot has zero remaining time while it may still have an unread expiration. Inspection does not consume counts.

`Disarm()` stops the timer and clears its interval and unread counts. Any rearming also resets unread counts. Passing a zero initial duration to `SetAfter`, or a zero timestamp to `SetAt`, disarms even with a nonzero interval; that supplied interval remains visible in `State`. Disarming does not interrupt a waiting read.

## Choose a clock and absolute deadline

| Clock | Origin and behavior |
| --- | --- |
| `Monotonic` (zero value) | Linux monotonic origin; excludes suspend time and ignores discontinuous wall-clock changes |
| `Realtime` | Unix epoch; absolute timers follow wall-clock changes |
| `Boottime` | Linux boot-time origin; includes suspend time but does not wake a suspended system |

Call `timerfd.Now(clock)` to obtain an `Instant` in the same clock domain as the timer. `Instant` has a `Clock` tag and normalized `Seconds`/`Nanoseconds` fields. For example, obtain `deadline, err := timerfd.Now(timerfd.Boottime)`, handle the error, increment `deadline.Seconds`, then call `timerfd.NewAt(deadline, 0, 0)`. It uses `deadline.Clock`. For an existing Boottime timer, call `timer.SetAt(deadline, 0, 0)`. The absolute-arming example shows the complete flow. When doing timestamp arithmetic, normalize nanoseconds into `[0, 1e9)` and check overflow. For Realtime only, a `time.Time` can be represented as `timerfd.Instant{Clock: timerfd.Realtime, Seconds: when.Unix(), Nanoseconds: int64(when.Nanosecond())}`. Do not use Unix timestamps for Monotonic or Boottime, or Go's private monotonic origin for Linux absolute timers. Obtain and use clock readings in the same time namespace.

`SetAt(deadline, interval, flags)` rejects a mismatched clock. Its interval is relative. A nonzero past deadline expires immediately; the all-zero timestamp disarms. Negative durations/timestamps, unnormalized nanoseconds, unknown clocks/flags, and invalid cancellation combinations match `os.ErrInvalid`. Absolute timestamps above signed 64-bit nanoseconds match `unix.EOVERFLOW`; the wrapper rejects them rather than silently accepting Linux's saturation. These input errors do not modify the timer.

Use `timerfd.CancelOnSet` only with `NewAt` or `SetAt` on a Realtime timer. It requests `unix.ECANCELED` after a discontinuous clock change. Without this flag, a backward clock change can instead cause a successful zero-byte read. `Read` preserves `(0, nil)` in that case; `ReadExpirations` returns zero and an error matching `io.ErrNoProgress`. Neither result means permanent EOF. Reevaluate the schedule after clock-change notification. Gradual clock adjustments do not trigger this cancellation mode.

Linux can apply a new absolute setting and still return `ECANCELED` when acknowledging a pending clock cancellation. Do not assume an error means the timer was unchanged: inspect `State()` before deciding whether to retry. Likewise, setters can return `EOVERFLOW` after applying a change if the previous kernel state cannot fit `time.Duration`; state inspection reports conversion errors without wrapping a value. The ECANCELED rearm side effect is verified in the isolated clock-controlled VM jobs; old-state overflow rejection remains source-reviewed. The package never adjusts the host clock.

## Reads, deadlines, and ownership

`Timer` implements `io.Reader` and `io.Closer`. `Read` requires at least eight bytes and normally returns one native-endian eight-byte count, leaving a larger buffer's tail untouched. Smaller buffers, including nil, match `unix.EINVAL` without consumption. `ReadExpirations` handles decoding. This is a record protocol; arbitrary stream copying is unsuitable. There is no write or seek interface.

Descriptors are atomically nonblocking and close-on-exec, while high-level reads wait through Go's poller. `SetReadDeadline` affects pending and future reads; zero `time.Time{}` clears it. Expired reads match `os.ErrDeadlineExceeded` and retain timeout semantics. Read deadlines do not change arming or prevent state inspection. To interrupt a reader on a disarmed timer, set a deadline or close it.

Always call `Close`. It releases the descriptor and wakes poll-blocked reads with `os.ErrClosed`; repeated close and valid operations after close also match `os.ErrClosed`. The zero `Timer` owns no resource and reports `os.ErrInvalid`. Invalid arguments take precedence after close; the zero value reports `os.ErrInvalid` first. Nil receivers are unsupported. Do not copy a timer after first use. Methods are safe concurrently, but sequences of calls are not transactions. A successful operation can win a race with close. The kernel destroys the timer when its last descriptor closes.

## Explicit readiness

Call `timer.Register(poller, epoll.Readable)` to join an [epoll readiness set](epoll.md). The [registration example](../timerfd/example_test.go) creates both owners, arms a one-shot timer, waits for its registration, and consumes the expiration through `ReadExpirations`. Readable means unread expirations or a pending clock cancellation; the subsequent read retains the timer's clock-change results and errors. Trigger modes and complete interest masks follow `epoll.Poller.Add`.

Register privately duplicates the timer with close-on-exec without changing arming, flags, or read deadlines. Close the returned registration or its poller separately; closing either leaves the timer usable. Closing the timer interrupts its reads but leaves the registration and kernel schedule alive until the duplicate is released. Failure returns nil, releases any acquired duplicate, and leaves the timer open. A nil poller, zero timer, or unknown interest bits match `os.ErrInvalid`; valid registration on a closed timer or poller matches `os.ErrClosed`. Other errors retain Poller.Add's behavior.

Readiness is advisory: another reader can consume expirations, and rearming or disarming clears pending counts. Bound subsequent I/O with `SetReadDeadline`; its deadline is independent of the Wait timeout. The timer keeps its descriptor private.

Kernel failures preserve errno identity through `errors.Is` and `errors.As`; policy denials remain observable. Initial omissions include alarm/wakeup clocks, clock adjustment, tick injection, adoption helpers, contexts, and exported ordinary files. See [GoDoc](../timerfd/doc.go), the [design note](agents/accepted-design/timerfd.md), and [verification guidance](verification.md).

Clock-changing integration tests are a separate opt-in mode for disposable VMs. Ordinary `make specs`, including root execution, leaves them disabled. See the [verification guide](verification.md) for `make verify-timerfd-container`, its explicit acknowledgment, and the dedicated CI machine jobs. Their observed results are recorded there.
