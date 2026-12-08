//go:build linux

package test

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/timerfd"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// MonotonicClockID identifies CLOCK_MONOTONIC for independent clock readings.
const MonotonicClockID = unix.CLOCK_MONOTONIC

// BoottimeClockID identifies CLOCK_BOOTTIME for independent clock readings.
const BoottimeClockID = unix.CLOCK_BOOTTIME

// RealtimeClockID identifies CLOCK_REALTIME for independent clock readings.
const RealtimeClockID = unix.CLOCK_REALTIME

// ArmedTimer checks a running schedule's interval and positive remaining time,
// allowing time to pass since arming or an earlier snapshot.
func ArmedTimer(t *testing.T, state timerfd.State, remaining, interval time.Duration) {
	t.Helper()
	require.Positive(t, state.Remaining)
	require.LessOrEqual(t, state.Remaining, remaining)
	require.Equal(t, interval, state.Interval)
}

// Clocks supplies named cases for every supported timer clock and its Linux ID.
// Each call returns independent table storage.
func Clocks() []ClockCase {
	return []ClockCase{
		{Name: "monotonic", Clock: timerfd.Monotonic, ID: MonotonicClockID},
		{Name: "realtime", Clock: timerfd.Realtime, ID: RealtimeClockID},
		{Name: "boottime", Clock: timerfd.Boottime, ID: BoottimeClockID},
	}
}

// ClockCase connects a readable test label, the public clock, and the kernel ID.
type ClockCase struct {
	Name  string
	Clock timerfd.Clock
	ID    int32
}

// ClockNanoseconds independently reads the selected Linux clock for ABI checks.
func ClockNanoseconds(t *testing.T, clock int32) int64 {
	t.Helper()
	var stamp unix.Timespec
	require.NoError(t, unix.ClockGettime(clock, &stamp))
	return stamp.Nano()
}

// RequireUnshiftedClock fails a required run or skips an optional case when
// the selected clock has a time namespace offset.
// Realtime and kernels without time namespaces always meet this prerequisite.
func RequireUnshiftedClock(t *testing.T, clock int32) {
	t.Helper()
	var name string
	switch clock {
	case MonotonicClockID:
		name = "monotonic"
	case BoottimeClockID:
		name = "boottime"
	case RealtimeClockID:
		return
	default:
		require.FailNowf(t, "unknown clock", "clock ID %d", clock)
	}

	data, err := os.ReadFile("/proc/self/timens_offsets")
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	require.NoError(t, err)
	for line := range strings.Lines(string(data)) {
		var (
			clockName            string
			seconds, nanoseconds int64
		)
		_, err := fmt.Sscan(line, &clockName, &seconds, &nanoseconds)
		require.NoError(t, err)
		if clockName != name {
			continue
		}
		if seconds != 0 || nanoseconds != 0 {
			options, err := testenv.FromEnvironment()
			require.NoError(t, err)
			reason := fmt.Sprintf("kernel clock comparison requires a zero %s namespace offset, got %d s, %d ns", name, seconds, nanoseconds)
			require.False(t, options.Required(), reason)
			t.Skip(reason)
		}
		return
	}
	require.FailNowf(t, "missing time namespace offset", "clock %s", name)
}

// AbsoluteTimerFlags independently reads Linux's retained arming flags from
// fdinfo and compares their native spelling with the requested public flags.
func AbsoluteTimerFlags(t *testing.T, fd int, flags timerfd.SetFlags) {
	t.Helper()
	options := unix.TFD_TIMER_ABSTIME
	if flags&timerfd.CancelOnSet != 0 {
		options |= unix.TFD_TIMER_CANCEL_ON_SET
	}
	require.Contains(t, FDInfo(t, fd), fmt.Sprintf("settime flags: 0%o\n", options), "the kernel must retain absolute/cancellation flags")
}
