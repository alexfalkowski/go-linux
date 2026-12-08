//go:build linux

package testenv

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/alexfalkowski/go-linux/v2/perf"
	"golang.org/x/sys/unix"
)

func checkPerf(report Report, options Options) (Report, error) {
	paranoid, err := os.ReadFile("/proc/sys/kernel/perf_event_paranoid")
	if err == nil {
		report.PerfEventParanoid = strings.TrimSpace(string(paranoid))
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	clock := perf.Config{Event: perf.Software(perf.TaskClock), Flags: perf.ExcludeKernel | perf.ExcludeHypervisor}
	counter, err := perf.Open(perf.CurrentThread(), clock)
	if err != nil {
		message := fmt.Sprintf("open a task clock with kernel and hypervisor exclusions: %v", err)
		report.PerfProbe = message
		unavailable := errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.ENOSYS)
		if unavailable && !options.Required() {
			report.Skip = "profile=perf prerequisite unavailable: " + message
			return report, nil
		}

		return report, fmt.Errorf("profile=perf prerequisite: %w", err)
	}

	if err := counter.Close(); err != nil {
		report.PerfProbe = err.Error()
		return report, fmt.Errorf("profile=perf prerequisite: %w", err)
	}

	if err := probePerfGroup(clock); err != nil {
		report.PerfProbe = err.Error()
		return report, fmt.Errorf("profile=perf prerequisite: %w", err)
	}
	if err := probePerfSampler(clock); err != nil {
		report.PerfProbe = err.Error()
		return report, fmt.Errorf("profile=perf prerequisite: %w", err)
	}

	report.PerfProbe = "available"
	return report, nil
}

func probePerfSampler(clock perf.Config) (err error) {
	sampler, err := perf.OpenSampler(perf.CurrentThread(), perf.SamplingConfig{
		Event: clock, Period: uint64(time.Millisecond), Fields: perf.SampleTime, RingPages: 1,
	})
	if err != nil {
		return fmt.Errorf("open and map a sample ring for a task clock: %w", err)
	}
	defer func() {
		err = errors.Join(err, sampler.Close())
	}()
	if err := sampler.Enable(); err != nil {
		return err
	}

	return sampler.Disable()
}

func probePerfGroup(clock perf.Config) (err error) {
	faults := perf.Config{Event: perf.Software(perf.PageFaults), Flags: clock.Flags}
	group, err := perf.OpenGroup(perf.CurrentThread(), clock, faults)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, group.Close())
	}()

	ids, err := group.IDs()
	if err != nil {
		return err
	}

	if err := group.Enable(); err != nil {
		return err
	}
	if err := group.Disable(); err != nil {
		return err
	}

	reading, err := group.Read()
	if err != nil {
		return err
	}
	if len(reading.Counts) != 2 {
		return errors.New("software group did not report both counters")
	}

	observedIDs := []uint64{reading.Counts[0].ID, reading.Counts[1].ID}
	matchedIDs := slices.Equal(observedIDs, ids) && observedIDs[0] != observedIDs[1]
	if !matchedIDs || reading.TimeRunning == 0 {
		return errors.New("software group did not report both event IDs and positive running time")
	}

	return group.Reset()
}
