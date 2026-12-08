//go:build linux

package test

import (
	"io"
	"io/fs"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// HugeTLBReservationLimits reads every native reservation limit in the group
// independently of the public page-size discovery API.
func HugeTLBReservationLimits(t *testing.T, path string) map[string]string {
	t.Helper()
	names, err := fs.Glob(os.DirFS(path), "hugetlb.*.rsvd.max")
	require.NoError(t, err)
	limits := make(map[string]string, len(names))
	for _, name := range names {
		data, err := ReadCgroupControl(path, name)
		require.NoError(t, err)
		limits[name] = strings.TrimSpace(string(data))
	}
	return limits
}

// RequireHugeTLBPool selects tests that need to consume a real huge page.
func RequireHugeTLBPool(t *testing.T) {
	t.Helper()
	options, err := testenv.FromEnvironment()
	require.NoError(t, err)
	if options.HugeTLBCoverage == testenv.SkipPoolAccounting {
		t.Skip("positive HugeTLB accounting requires hugetlb-pool=true and a disposable runner with free default-size pages")
	}
}

// DefaultHugeTLBPageSize reads the default explicit huge-page size from Linux.
func DefaultHugeTLBPageSize(t *testing.T) cgroup.HugePageSize {
	t.Helper()
	info, err := os.ReadFile("/proc/meminfo")
	require.NoError(t, err)
	for line := range strings.SplitSeq(string(info), "\n") {
		if value, ok := strings.CutPrefix(line, "Hugepagesize:"); ok {
			fields := strings.Fields(value)
			require.Len(t, fields, 2)
			require.Equal(t, "kB", fields[1])
			kib, err := strconv.ParseUint(fields[0], 10, 32)
			require.NoError(t, err)
			return cgroup.HugePageSize(kib << 10)
		}
	}
	require.FailNow(t, "Linux did not report a default HugeTLB page size")
	return 0
}

// HugeTLBWorkloadChild runs a one-page anonymous mapping after the test moves
// the child into the target group. Charge mode pauses before and after faulting
// so the parent can inspect reservation, fault, and release accounting.
func HugeTLBWorkloadChild(t *testing.T) {
	t.Helper()
	mode := os.Args[len(os.Args)-1]
	flags := unix.MAP_PRIVATE | unix.MAP_ANONYMOUS | unix.MAP_HUGETLB
	switch mode {
	case "hugetlb-reserve", "hugetlb-charge":
	case "hugetlb-fault":
		flags |= unix.MAP_NORESERVE
	default:
		return
	}

	size := DefaultHugeTLBPageSize(t)
	if size > math.MaxInt {
		require.FailNow(t, "HugeTLB fixture page size exceeds the addressable mapping length")
		return
	}

	var start [1]byte
	_, err := os.Stdout.Write([]byte{1})
	require.NoError(t, err)
	_, err = io.ReadFull(os.Stdin, start[:])
	require.NoError(t, err)

	data, err := unix.Mmap(-1, 0, int(size), unix.PROT_READ|unix.PROT_WRITE, flags)
	if err != nil {
		if mode == "hugetlb-reserve" {
			require.ErrorIs(t, err, unix.ENOMEM)
			return
		}
		require.NoError(t, err)
		return
	}

	t.Cleanup(func() {
		require.NoError(t, unix.Munmap(data))
	})
	if mode == "hugetlb-reserve" {
		require.FailNow(t, "the HugeTLB reservation unexpectedly succeeded")
		return
	}
	if mode == "hugetlb-fault" {
		// Let the bounded child report the rejected memory access to its parent.
		previous := debug.SetPanicOnFault(true)
		defer debug.SetPanicOnFault(previous)
		require.Panics(t, func() {
			data[0] = 1
		})
		return
	}

	holdHugeTLBCharge(t, data)
}

// Keep the mapping alive until the parent has observed both charge phases.
func holdHugeTLBCharge(t *testing.T, data []byte) {
	t.Helper()
	_, err := os.Stdout.Write([]byte{2})
	require.NoError(t, err)
	var start [1]byte
	_, err = io.ReadFull(os.Stdin, start[:])
	require.NoError(t, err)
	data[0] = 1
	_, err = os.Stdout.Write([]byte{3})
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, os.Stdin)
	require.NoError(t, err)
}
