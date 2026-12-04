//go:build linux

package test

import (
	"testing"

	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/alexfalkowski/go-linux/v2/perf"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// PerfEventOpenSyscall identifies performance counter acquisition for
// prerequisite denial tests.
const PerfEventOpenSyscall = unix.SYS_PERF_EVENT_OPEN

// RequirePerf selects live performance counter tests and probes their runner.
func RequirePerf(t *testing.T) {
	t.Helper()

	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.Profile != "perf" {
		t.Skip("live performance counter scenarios require profile=perf")
	}
	report, err := testenv.Check(options)
	require.NoError(t, err)
	if report.Skip != "" {
		t.Skip(report.Skip)
	}
}

// PerfSoftware selects a software event with kernel and hypervisor exclusions requested.
func PerfSoftware(event perf.SoftwareEvent) perf.Config {
	return perf.Config{Event: perf.Software(event), Flags: perf.ExcludeKernel | perf.ExcludeHypervisor}
}

// PerfDescriptors independently observes open performance counter descriptors.
func PerfDescriptors(t *testing.T) []int {
	t.Helper()

	var descriptors []int
	for fd, target := range Descriptors(t) {
		if target == "anon_inode:[perf_event]" {
			descriptors = append(descriptors, fd)
		}
	}
	return descriptors
}

// PerfDescriptorID obtains an observed descriptor's event ID from the kernel.
func PerfDescriptorID(t *testing.T, fd int) uint64 {
	t.Helper()

	id, err := unix.IoctlGetUint64(fd, unix.PERF_EVENT_IOC_ID)
	require.NoError(t, err)
	return id
}

// OpenNativeCPUCounter checks Linux's permission for a disabled, whole-CPU
// clock with kernel and hypervisor exclusions requested. It leaves no descriptor open.
func OpenNativeCPUCounter(t *testing.T, cpu int) error {
	t.Helper()

	attr := unix.PerfEventAttr{
		Size:   unix.PERF_ATTR_SIZE_VER0,
		Type:   unix.PERF_TYPE_SOFTWARE,
		Config: unix.PERF_COUNT_SW_CPU_CLOCK,
		Bits:   unix.PerfBitDisabled | unix.PerfBitExcludeKernel | unix.PerfBitExcludeHv,
	}
	fd, err := unix.PerfEventOpen(&attr, -1, cpu, -1, unix.PERF_FLAG_FD_CLOEXEC)
	if err != nil {
		return err
	}
	require.NoError(t, unix.Close(fd))
	return nil
}
