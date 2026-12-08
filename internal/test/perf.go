//go:build linux

package test

import (
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/internal/testenv"
	"github.com/alexfalkowski/go-linux/v7/mmap"
	"github.com/alexfalkowski/go-linux/v7/perf"
	"github.com/alexfalkowski/go-linux/v7/seccomp"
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

// PerfMappingCount counts live perf event mappings independently through procfs.
func PerfMappingCount(t *testing.T) int {
	t.Helper()

	data, err := os.ReadFile("/proc/self/maps")
	require.NoError(t, err)
	return strings.Count(string(data), "[perf_event]")
}

// PerfDescriptorID obtains an observed descriptor's event ID from the kernel.
func PerfDescriptorID(t *testing.T, fd int) uint64 {
	t.Helper()

	id, err := unix.IoctlGetUint64(fd, unix.PERF_EVENT_IOC_ID)
	require.NoError(t, err)
	return id
}

// ObservePerfCount retains a duplicate of a sampler's descriptor so a test
// can read its native event count even after the sampler closes its descriptor.
func ObservePerfCount(t *testing.T, fd int) func() uint64 {
	t.Helper()

	duplicate, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	require.NoError(t, err)
	file := OwnDescriptor(t, duplicate, "perf count observer")
	return func() uint64 {
		t.Helper()
		var count uint64
		err := binary.Read(file, binary.NativeEndian, &count)
		require.NoError(t, err)
		return count
	}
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

// FaultSampler opens a disabled sampler for the calling thread's minor faults.
func FaultSampler(t *testing.T, fields perf.SampleFields, pages int) *perf.Sampler {
	t.Helper()

	sampler, err := perf.OpenSampler(perf.CurrentThread(), perf.SamplingConfig{
		Event: PerfSoftware(perf.MinorPageFaults), Period: 1, Fields: fields, RingPages: pages,
	})
	require.NoError(t, err)
	Cleanup(t, sampler)
	return sampler
}

// PerfFaultPages creates test-owned anonymous pages for fault measurements.
func PerfFaultPages(t *testing.T, count int) *mmap.Region {
	t.Helper()

	pages, err := mmap.Anonymous(count*os.Getpagesize(), mmap.Options{Protection: mmap.Write})
	require.NoError(t, err)
	Cleanup(t, pages)

	// Each first write should fault one base page. Kernels built without
	// transparent huge pages already do this and reject the advice with EINVAL.
	if err := pages.Advise(mmap.NoHugePage); err != nil {
		require.ErrorIs(t, err, unix.EINVAL)
	}
	return pages
}

// SamplePageFaults generates a bounded batch of minor faults on the calling
// thread. The caller keeps it locked to the thread that opened the sampler.
func SamplePageFaults(t *testing.T, sampler *perf.Sampler, pages *mmap.Region) {
	t.Helper()

	require.NoError(t, pages.Advise(mmap.DontNeed))
	data := pages.Bytes()
	pageSize := os.Getpagesize()

	err := sampler.Enable()
	require.NoError(t, err)
	for offset := 0; offset < len(data); offset += pageSize {
		data[offset] = 1
	}
	require.NoError(t, sampler.Disable())
}

// DenyPerfRingMapping refuses shared mappings on the locked test thread.
// Use in a bounded child. Private and anonymous Go runtime mappings remain available.
func DenyPerfRingMapping(t *testing.T) {
	t.Helper()
	const mappingFlagsOffset = seccomp.ArgumentsOffset + 3*8
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_MMAP, Jf: 3},
		{Code: seccomp.LoadWord, K: mappingFlagsOffset},
		{Code: seccomp.JumpEqual, K: unix.MAP_SHARED, Jf: 1},
		{Code: seccomp.Return, K: uint32(seccomp.Errno) | uint32(unix.ENOMEM)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
	require.NoError(t, filter.Load(seccomp.Options{
		Synchronization: seccomp.CallingThread,
		Privileges:      seccomp.SetNoNewPrivileges,
	}))
}

// DenyPerfRingUnmap refuses munmap of a one-data-page perf ring, including
// its metadata page, on the locked thread of a bounded child.
func DenyPerfRingUnmap(t *testing.T) {
	t.Helper()
	require.Equal(t, "seccomp-isolated", os.Args[len(os.Args)-1])

	length := uint32(2 * os.Getpagesize()) //nolint:gosec // Two native pages fit in a 32-bit seccomp word on amd64 and arm64.
	filter := SeccompFilter(t, []seccomp.Instruction{
		{Code: seccomp.LoadWord, K: seccomp.SyscallOffset},
		{Code: seccomp.JumpEqual, K: unix.SYS_MUNMAP, Jf: 3},
		{Code: seccomp.LoadWord, K: seccomp.ArgumentsOffset + 8},
		{Code: seccomp.JumpEqual, K: length, Jf: 1},
		{Code: seccomp.Return, K: uint32(seccomp.Errno) | uint32(unix.EACCES)},
		{Code: seccomp.Return, K: uint32(seccomp.Allow)},
	})
	require.NoError(t, filter.Load(seccomp.Options{
		Synchronization: seccomp.CallingThread,
		Privileges:      seccomp.SetNoNewPrivileges,
	}))
}
