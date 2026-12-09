//go:build linux

package cgroup_test

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMemoryStatPreservesOptionalCounters(t *testing.T) {
	stats, err := cgroup.ParseCounters([]byte("anon 8192\nfile 0\npgfault 7\nnew_counter 42\n"))

	require.NoError(t, err)
	require.Equal(t, map[string]uint64{"anon": 8192, "file": 0, "pgfault": 7, "new_counter": 42}, stats)
	require.NotContains(t, stats, "zswap")
}

func TestMemoryMinRoundsProtectionAndAcceptsMax(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)
	page := cgroup.Limit(os.Getpagesize())

	require.NoError(t, leaf.SetMemoryMin(page+1))
	require.Equal(t, page, test.Value(t, leaf.MemoryMin))

	require.NoError(t, leaf.SetMemoryMin(cgroup.Max))
	require.Equal(t, cgroup.Max, test.Value(t, leaf.MemoryMin))
}

func TestMemoryLowRoundsProtectionAndCanBeCleared(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)
	page := cgroup.Limit(os.Getpagesize())

	require.NoError(t, leaf.SetMemoryLow(page+1))
	require.Equal(t, page, test.Value(t, leaf.MemoryLow))
	require.Zero(t, test.Value(t, leaf.MemoryMin), "soft protection leaves hard protection at its default")

	require.NoError(t, leaf.SetMemoryLow(0))
	require.Zero(t, test.Value(t, leaf.MemoryLow))
}

func TestMemoryPeakRetainsUsageAfterWorkloadExits(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)
	before := test.Value(t, leaf.MemoryPeak)
	ctx, command := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-memory")
	input := test.StartCgroupWorkload(t, command)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		current, err := leaf.MemoryCurrent()
		require.NoError(collect, err)
		require.Greater(collect, current, before+(32<<20))
	}, 5*time.Second, 10*time.Millisecond)
	charged := test.Value(t, leaf.MemoryCurrent)

	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())

	require.Less(t, test.Value(t, leaf.MemoryCurrent), charged)
	require.GreaterOrEqual(t, test.Value(t, leaf.MemoryPeak), charged)
}

func TestMemoryEventsLocalExcludesDescendantLimitHits(t *testing.T) {
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Memory}, nil))
	leaf := test.CgroupChild(t, parent, "leaf")
	require.NoError(t, leaf.SetMemoryHigh(8<<20))
	eventsAreLocal := test.CgroupMemoryEventsAreLocal(t, path)
	parentBefore := test.Value(t, parent.MemoryEvents)
	localBefore := test.Value(t, parent.MemoryEventsLocal)
	leafBefore := test.Value(t, leaf.MemoryEventsLocal)
	ctx, command := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-memory")
	input := test.StartCgroupWorkload(t, command)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		events, err := leaf.MemoryEventsLocal()
		require.NoError(collect, err)
		require.Greater(collect, events["high"], leafBefore["high"])
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, leaf.SetMemoryHigh(cgroup.Max))
	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())

	require.Equal(t, localBefore["high"], test.Value(t, parent.MemoryEventsLocal)["high"])
	parentHigh := test.Value(t, parent.MemoryEvents)["high"]
	if eventsAreLocal {
		require.Equal(t, parentBefore["high"], parentHigh)
	} else {
		leafHits := test.Value(t, leaf.MemoryEventsLocal)["high"] - leafBefore["high"]
		require.Equal(t, parentBefore["high"]+leafHits, parentHigh)
	}
}

func TestMemorySwapHighCanBeLoweredAndReset(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)
	page := cgroup.Limit(os.Getpagesize())

	require.NoError(t, leaf.SetMemorySwapHigh(2*page+1))
	require.Equal(t, 2*page, test.Value(t, leaf.MemorySwapHigh))
	require.Equal(t, cgroup.Max, test.Value(t, leaf.MemorySwapMax), "the throttle threshold leaves the hard limit at its default")

	require.NoError(t, leaf.SetMemorySwapHigh(cgroup.Max))
	require.Equal(t, cgroup.Max, test.Value(t, leaf.MemorySwapHigh))
}

func TestMemorySwapMaxCanProhibitNewSwapCharges(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)
	page := cgroup.Limit(os.Getpagesize())

	require.Equal(t, cgroup.Max, test.Value(t, leaf.MemorySwapMax))
	require.NoError(t, leaf.SetMemorySwapMax(page+1))
	require.Equal(t, page, test.Value(t, leaf.MemorySwapMax))

	require.NoError(t, leaf.SetMemorySwapMax(0))
	require.Zero(t, test.Value(t, leaf.MemorySwapMax))
}

func TestMemorySwapSnapshotsReportAnEmptyGroup(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)

	require.Zero(t, test.Value(t, leaf.MemorySwapCurrent))
	require.Zero(t, test.Value(t, leaf.MemorySwapPeak))
	events := test.Value(t, leaf.MemorySwapEvents)
	for _, counter := range []string{"high", "max", "fail"} {
		require.Contains(t, events, counter)
		require.Zero(t, events[counter])
	}
}

func TestReclaimMemoryRespectsHardProtectionOfDescendants(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Memory}, nil))
	leaf := test.CgroupChild(t, parent, "leaf")
	require.NoError(t, leaf.SetMemoryMin(cgroup.Max))
	cache, before := test.ChargeCgroupFileCache(t, leaf)

	require.ErrorIs(t, parent.ReclaimMemory(4<<20, 0), test.ErrTryAgain)
	require.Equal(t, before, test.ResidentPages(t, cache), "hard protection must preserve the charged file cache")

	require.NoError(t, leaf.SetMemoryMin(0))
	require.NoError(t, parent.ReclaimMemory(4<<20, 0))
	require.Less(t, test.ResidentPages(t, cache), before, "reclaim must evict file pages from the descendant")
}

func TestReclaimMemoryCanFreePagesWhenReturningEAGAIN(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)
	cache, before := test.ChargeCgroupFileCache(t, leaf)

	err := leaf.ReclaimMemory(64<<20, 0)

	require.ErrorIs(t, err, test.ErrTryAgain)
	require.Less(t, test.ResidentPages(t, cache), before)
}

func TestReclaimMemoryAcceptsNativeSwappinessModes(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Memory)

	for _, swappiness := range []cgroup.ReclaimSwappiness{cgroup.ReclaimDefaultSwappiness, 0, 200, cgroup.ReclaimAnonOnly} {
		require.NoError(t, leaf.ReclaimMemory(0, swappiness), "the kernel must accept the encoded swappiness %d", swappiness)
	}
}

func TestReclaimMemoryReturnsInterruptedWrite(t *testing.T) {
	group := test.DelegatedCgroupProcess(t)
	if group == nil {
		return
	}

	var err error
	test.LockedThread(t, func() {
		test.RefuseWrites(t, test.ErrInterrupted)
		err = group.ReclaimMemory(4<<20, cgroup.ReclaimDefaultSwappiness)
	})
	require.ErrorIs(t, err, test.ErrInterrupted)
}

func TestReclaimMemoryAnonOnlyMatchesNativeReclaimWithSwapDisabled(t *testing.T) {
	// Request more than either fixture holds so partial reclaim returns EAGAIN.
	const request = 64 << 20
	native, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, native.SetMemorySwapMax(0))
	nativeCache, nativeBefore := test.ChargeCgroupFileCache(t, native)

	require.ErrorIs(t, test.ReclaimCgroupAnonOnly(t, path, request), test.ErrTryAgain)
	nativeAfter := test.ResidentPages(t, nativeCache)

	leaf := test.DelegatedCgroup(t)
	require.NoError(t, leaf.SetMemorySwapMax(0))
	cache, before := test.ChargeCgroupFileCache(t, leaf)

	require.ErrorIs(t, leaf.ReclaimMemory(request, cgroup.ReclaimAnonOnly), test.ErrTryAgain)
	after := test.ResidentPages(t, cache)
	t.Logf("resident file pages with swap disabled: native %d to %d, ReclaimMemory %d to %d", nativeBefore, nativeAfter, before, after)
	if nativeAfter < nativeBefore {
		require.Less(t, after, before, "this kernel evicts file pages for swappiness=max when swap is unavailable")
	} else {
		require.Equal(t, nativeBefore, nativeAfter)
		require.Equal(t, before, after, "this kernel preserves file pages during anonymous-only reclaim")
	}
}

func TestReclaimMemoryRejectsInvalidSwappinessBeforeOpening(t *testing.T) {
	var group cgroup.Group

	for _, swappiness := range []cgroup.ReclaimSwappiness{-3, 201} {
		err := group.ReclaimMemory(4096, swappiness)

		require.ErrorIs(t, err, os.ErrInvalid)
		var pathError *os.PathError
		require.ErrorAs(t, err, &pathError)
		require.Equal(t, "write", pathError.Op, "validation precedes opening memory.reclaim")
	}
}

func TestReclaimMemoryPreservesClosedGroupError(t *testing.T) {
	group := test.CurrentCgroup(t)
	require.NoError(t, group.Close())

	require.ErrorIs(t, group.ReclaimMemory(4096, cgroup.ReclaimDefaultSwappiness), os.ErrClosed)
}
