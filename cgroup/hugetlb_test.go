//go:build linux

package cgroup_test

import (
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestHugeTLBPageSizesIgnoreChildCgroups(t *testing.T) {
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.HugeTLB}, nil))
	group := test.CgroupChild(t, parent, "workload")
	limits := test.HugeTLBReservationLimits(t, filepath.Join(path, "workload"))
	require.NotEmpty(t, limits)
	want, err := group.HugeTLBPageSizes()
	require.NoError(t, err)
	require.Len(t, want, len(limits))

	// Fill several directory batches with children whose names resemble controls.
	for i := range 64 {
		name := "hugetlb." + strconv.Itoa(2*i+3) + "KB.current"
		child := test.CgroupChild(t, group, name)
		require.NoError(t, child.Close())
	}

	sizes, err := group.HugeTLBPageSizes()
	require.NoError(t, err)
	require.Equal(t, want, sizes)
}

func TestHugeTLBLimitsRoundDownAndReset(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.HugeTLB)
	defaultSize := test.DefaultHugeTLBPageSize(t)
	sizes, err := leaf.HugeTLBPageSizes()
	require.NoError(t, err)
	require.Contains(t, sizes, defaultSize, "include Linux's default explicit huge-page size")
	require.True(t, slices.IsSorted(sizes), "page sizes are ordered numerically")

	for _, size := range sizes {
		if size >= math.MaxInt64 {
			require.FailNow(t, "HugeTLB fixture size cannot be represented as a finite limit")
			return
		}

		pageLimit := cgroup.Limit(size)
		require.NoError(t, leaf.SetHugeTLBMax(size, cgroup.HugePageFault, pageLimit+1))
		require.NoError(t, leaf.SetHugeTLBMax(size, cgroup.HugePageReservation, 0))

		faultLimit, err := leaf.HugeTLBMax(size, cgroup.HugePageFault)
		require.NoError(t, err)
		require.Equal(t, pageLimit, faultLimit, "fault limit rounds down independently of reservations")
		reservationLimit, err := leaf.HugeTLBMax(size, cgroup.HugePageReservation)
		require.NoError(t, err)
		require.Zero(t, reservationLimit)

		require.NoError(t, leaf.SetHugeTLBMax(size, cgroup.HugePageFault, cgroup.Max))
		require.NoError(t, leaf.SetHugeTLBMax(size, cgroup.HugePageReservation, cgroup.Max))
		faultLimit, err = leaf.HugeTLBMax(size, cgroup.HugePageFault)
		require.NoError(t, err)
		require.Equal(t, cgroup.Max, faultLimit)
		reservationLimit, err = leaf.HugeTLBMax(size, cgroup.HugePageReservation)
		require.NoError(t, err)
		require.Equal(t, cgroup.Max, reservationLimit)
	}
}

func TestHugeTLBRefusedChargesAreCountedAtTheOrigin(t *testing.T) {
	for _, fixture := range []struct {
		name   string
		mode   string
		charge cgroup.HugePageCharge
	}{
		{name: "reservation", mode: "hugetlb-reserve", charge: cgroup.HugePageReservation},
		{name: "fault", mode: "hugetlb-fault", charge: cgroup.HugePageFault},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			parent := test.CgroupWithController(t, cgroup.HugeTLB)
			require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.HugeTLB}, nil))
			leaf := test.CgroupChild(t, parent, "workload")
			size := test.DefaultHugeTLBPageSize(t)
			require.NoError(t, parent.SetHugeTLBMax(size, fixture.charge, 0))
			ctx, command := test.Command(t, "TestHugeTLBWorkloadChild", "--", fixture.mode)
			input := test.StartCgroupWorkload(t, command)
			require.NoError(t, leaf.AddProcess(command.Process.Pid))

			_, err := io.WriteString(input, "\n")
			require.NoError(t, err)
			require.NoError(t, command.Wait(), "the child must observe the expected charge refusal")
			require.NoError(t, ctx.Err())

			local, err := leaf.HugeTLBEventsLocal(size)
			require.NoError(t, err)
			require.Contains(t, local, "max")
			require.Positive(t, local["max"], "a limit event distinguishes refusal from an empty global pool")
			events, err := parent.HugeTLBEvents(size)
			require.NoError(t, err)
			require.Equal(t, local["max"], events["max"], "hierarchical events include descendant refusals")
			local, err = parent.HugeTLBEventsLocal(size)
			require.NoError(t, err)
			require.Subset(t, local, map[string]uint64{"max": 0}, "the enforcing group's local count excludes its descendants")
		})
	}
}

func TestHugeTLBReservationAndFaultAccounting(t *testing.T) {
	test.RequireHugeTLBPool(t)
	leaf := test.CgroupWithController(t, cgroup.HugeTLB)
	size := test.DefaultHugeTLBPageSize(t)
	ctx, command := test.Command(t, "TestHugeTLBWorkloadChild", "--", "hugetlb-charge")
	input, output := test.StartCgroupWorkloadWithOutput(t, command)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.Equal(t, byte(2), test.ChildMarker(t, output), "reserved without faulting")
	reserved, err := leaf.HugeTLBCurrent(size, cgroup.HugePageReservation)
	require.NoError(t, err)
	require.Equal(t, uint64(size), reserved)
	faulted, err := leaf.HugeTLBCurrent(size, cgroup.HugePageFault)
	require.NoError(t, err)
	require.Zero(t, faulted)

	_, err = io.WriteString(input, "\n")
	require.NoError(t, err)
	require.Equal(t, byte(3), test.ChildMarker(t, output), "faulted the reserved page")
	faulted, err = leaf.HugeTLBCurrent(size, cgroup.HugePageFault)
	require.NoError(t, err)
	require.Equal(t, uint64(size), faulted)
	stats, err := leaf.HugeTLBNUMAStat(size)
	require.NoError(t, err)
	require.Equal(t, faulted, stats["total"])
	delete(stats, "total")
	require.Contains(t, slices.Collect(maps.Values(stats)), faulted, "one NUMA node owns the faulted page")

	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())
	reserved, err = leaf.HugeTLBCurrent(size, cgroup.HugePageReservation)
	require.NoError(t, err)
	require.Zero(t, reserved, "unmapping releases reservations")
	faulted, err = leaf.HugeTLBCurrent(size, cgroup.HugePageFault)
	require.NoError(t, err)
	require.Zero(t, faulted, "unmapping releases faulted pages")
}

func TestHugeTLBReportsMissingControls(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "leaf")
	size := test.DefaultHugeTLBPageSize(t)

	sizes, err := leaf.HugeTLBPageSizes()
	require.NoError(t, err)
	require.Empty(t, sizes)
	_, err = leaf.HugeTLBMax(size, cgroup.HugePageFault)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorIs(t, leaf.SetHugeTLBMax(size, cgroup.HugePageReservation, 0), os.ErrNotExist)
}

func TestHugeTLBRejectsInvalidSizeOrCharge(t *testing.T) {
	group := test.CurrentCgroup(t)
	for _, size := range []cgroup.HugePageSize{0, 512, 3 << 20} {
		_, err := group.HugeTLBMax(size, cgroup.HugePageFault)
		require.ErrorIs(t, err, os.ErrInvalid)
	}
	_, err := group.HugeTLBCurrent(2<<20, cgroup.HugePageCharge(255))
	require.ErrorIs(t, err, os.ErrInvalid)
}

func TestParseHugeTLBNUMAStatPreservesUnknownFields(t *testing.T) {
	stats, err := cgroup.ParseHugeTLBNUMAStat([]byte("total=4194304 N0=2097152 N9=2097152 future=7\n"))
	require.NoError(t, err)
	require.Equal(t, map[string]uint64{"total": 4194304, "N0": 2097152, "N9": 2097152, "future": 7}, stats)
}

func TestParseHugeTLBNUMAStatRejectsMalformedRecords(t *testing.T) {
	for _, input := range []string{"", "N0=0", "total=0 N0", "total=1 N0=-1", "total=0 N0=0 N0=1", "total=0\nN0=0", "total=18446744073709551616"} {
		t.Run(input, func(t *testing.T) {
			stats, err := cgroup.ParseHugeTLBNUMAStat([]byte(input))
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, stats)
		})
	}
}

func TestHugeTLBWorkloadChild(t *testing.T) {
	test.HugeTLBWorkloadChild(t)
}
