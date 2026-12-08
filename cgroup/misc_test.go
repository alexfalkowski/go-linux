//go:build linux

package cgroup_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestParseMiscMaxPreservesResourcesAndUnsignedRange(t *testing.T) {
	data := []byte("sev 0\nsev_es max\ntdx 18446744073709551614\nfuture_resource 4\n")

	limits, err := cgroup.ParseMiscMax(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.MiscResource]cgroup.MiscLimit{
		cgroup.MiscSEV: 0, cgroup.MiscSEVES: cgroup.MiscUnlimited, cgroup.MiscTDX: 18446744073709551614,
		"future_resource": 4,
	}, limits)
}

func TestParseMiscCountersRetainsZeroAndUnknownResources(t *testing.T) {
	data := []byte("sev 0\nfuture_resource 18446744073709551615\n")

	counters, err := cgroup.ParseMiscCounters(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.MiscResource]uint64{cgroup.MiscSEV: 0, "future_resource": 18446744073709551615}, counters)
}

func TestParseMiscEventsRetainsFullKeys(t *testing.T) {
	data := []byte("sev.max 2\nsev.future_event 0\nfuture_resource.max 4\n")

	events, err := cgroup.ParseMiscEvents(data)
	require.NoError(t, err)
	require.Equal(t, map[string]uint64{"sev.max": 2, "sev.future_event": 0, "future_resource.max": 4}, events)
}

func TestMiscParsersAcceptEmptySnapshots(t *testing.T) {
	limits, err := cgroup.ParseMiscMax(nil)
	require.NoError(t, err)
	require.Empty(t, limits)

	usage, err := cgroup.ParseMiscCounters(nil)
	require.NoError(t, err)
	require.Empty(t, usage)

	events, err := cgroup.ParseMiscEvents(nil)
	require.NoError(t, err)
	require.Empty(t, events)
}

func TestMiscParsersRejectMalformedRecordsWithoutPartialResults(t *testing.T) {
	for _, scenario := range []struct {
		name string
		line string
	}{
		{name: "duplicate", line: "sev 2"},
		{name: "missing-count", line: "tdx"},
		{name: "extra-field", line: "tdx 1 extra"},
		{name: "negative-count", line: "tdx -1"},
		{name: "hexadecimal-count", line: "tdx 0x1"},
		{name: "overflow", line: "tdx 18446744073709551616"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			data := []byte("sev 1\n" + scenario.line + "\n")

			limits, err := cgroup.ParseMiscMax(data)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, limits)

			usage, err := cgroup.ParseMiscCounters(data)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, usage)
		})
	}
}

func TestMiscCountersRejectUnlimited(t *testing.T) {
	_, err := cgroup.ParseMiscCounters([]byte("sev max\n"))
	require.ErrorIs(t, err, os.ErrInvalid)

	_, err = cgroup.ParseMiscEvents([]byte("sev.max max\n"))
	require.ErrorIs(t, err, os.ErrInvalid)
}

func TestSetMiscMaxRejectsInvalidResourceNames(t *testing.T) {
	var group cgroup.Group

	for _, resource := range []cgroup.MiscResource{"", "../sev", "sev\x00", "sev tdx", "sev\ntdx"} {
		require.ErrorIs(t, group.SetMiscMax(resource, 0), os.ErrInvalid)
	}
}

func TestSetMiscMaxRejectsUnsupportedResource(t *testing.T) {
	var group cgroup.Group

	require.ErrorIs(t, group.SetMiscMax("future_resource", 0), test.ErrNotSupported)
}

func TestMiscFilesFollowDelegation(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "workload")

	_, err := leaf.MiscCurrent()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorIs(t, leaf.SetMiscMax(cgroup.MiscSEV, 0), os.ErrNotExist)

	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Misc}, nil))
	current := test.Value(t, leaf.MiscCurrent)
	limits := test.Value(t, leaf.MiscMax)
	require.Len(t, limits, len(current))
	require.Equal(t, current, test.Value(t, leaf.MiscPeak))
	for resource, count := range current {
		require.Zero(t, count, "empty workload usage for %s", resource)
		require.Equal(t, cgroup.MiscUnlimited, limits[resource])
	}
	localEvents := test.Value(t, leaf.MiscEventsLocal)
	require.Equal(t, localEvents, test.Value(t, leaf.MiscEvents))
	for event, count := range localEvents {
		require.Zero(t, count, "empty workload events for %s", event)
	}

	_, err = leaf.MiscCapacity()
	require.ErrorIs(t, err, os.ErrNotExist, "the hierarchy capacity belongs to the real root")
}

func TestSetMiscMaxReportsUnconfiguredResource(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Misc)
	limits := test.Value(t, leaf.MiscMax)

	// SEV and TDX are supplied by different CPU vendors. At least one is
	// unconfigured on the supported native architectures.
	resource := cgroup.MiscSEV
	if _, configured := limits[resource]; configured {
		resource = cgroup.MiscTDX
	}
	require.NotContains(t, limits, resource)
	require.ErrorIs(t, leaf.SetMiscMax(resource, 0), test.ErrInvalidArgument)
}

func TestSetMiscMaxPreservesWritePermissionError(t *testing.T) {
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Misc}, nil))
	leaf := test.CgroupChild(t, parent, "workload")

	t.Run("write without DAC override", func(t *testing.T) {
		test.MakeCgroupControlReadOnly(t, filepath.Join(path, "workload", "misc.max"))

		require.ErrorIs(t, leaf.SetMiscMax(cgroup.MiscSEV, 1), test.ErrPermissionDenied)
	})
}

func TestMiscSEVLimitRoundTrips(t *testing.T) {
	test.RequireMiscSEV(t)
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Misc}, nil))
	leaf := test.CgroupChild(t, parent, "workload")
	limits := test.Value(t, leaf.MiscMax)
	require.Equal(t, cgroup.MiscUnlimited, limits[cgroup.MiscSEV])

	require.NoError(t, leaf.SetMiscMax(cgroup.MiscSEV, 0))
	zero, present := test.Value(t, leaf.MiscMax)[cgroup.MiscSEV]
	require.True(t, present)
	require.Zero(t, zero)

	const largestFinite cgroup.MiscLimit = 18446744073709551614
	require.NoError(t, leaf.SetMiscMax(cgroup.MiscSEV, largestFinite))
	raw, err := test.ReadCgroupControl(filepath.Join(path, "workload"), "misc.max")
	require.NoError(t, err)
	require.Contains(t, string(raw), "sev 18446744073709551614\n")
	require.Equal(t, largestFinite, test.Value(t, leaf.MiscMax)[cgroup.MiscSEV])

	require.NoError(t, leaf.SetMiscMax(cgroup.MiscSEV, cgroup.MiscUnlimited))
	require.Equal(t, limits, test.Value(t, leaf.MiscMax))
}

func TestMiscSEVAncestorLimitRefusesAndAccountsForCharges(t *testing.T) {
	test.RequireMiscSEV(t)
	delegated := test.DelegatedCgroup(t)
	require.NoError(t, delegated.SetControllers([]cgroup.Controller{cgroup.Misc}, nil))
	ancestor := test.CgroupChild(t, delegated, "ancestor")
	require.NoError(t, ancestor.SetControllers([]cgroup.Controller{cgroup.Misc}, nil))
	limiter := test.CgroupChild(t, ancestor, "limiter")
	require.NoError(t, limiter.SetControllers([]cgroup.Controller{cgroup.Misc}, nil))
	leaf := test.CgroupChild(t, limiter, "workload")
	require.NoError(t, limiter.SetMiscMax(cgroup.MiscSEV, 1))
	ctx, command := test.Command(t, "TestMiscSEVWorkloadChild", "--", "misc-sev-workload")
	input, output := test.StartCgroupWorkloadWithOutput(t, command)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.Equal(t, byte(2), test.ChildMarker(t, output), "the second ASID charge reached the ancestor's limit")
	require.Equal(t, uint64(1), test.Value(t, leaf.MiscCurrent)[cgroup.MiscSEV])
	require.Equal(t, uint64(1), test.Value(t, limiter.MiscCurrent)[cgroup.MiscSEV])
	require.Equal(t, uint64(1), test.Value(t, limiter.MiscEventsLocal)["sev.max"])
	require.Equal(t, uint64(1), test.Value(t, ancestor.MiscEvents)["sev.max"])
	require.Zero(t, test.Value(t, ancestor.MiscEventsLocal)["sev.max"])
	require.Zero(t, test.Value(t, leaf.MiscEvents)["sev.max"])

	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())
	require.Zero(t, test.Value(t, limiter.MiscCurrent)[cgroup.MiscSEV])
	require.Equal(t, uint64(1), test.Value(t, limiter.MiscPeak)[cgroup.MiscSEV])
}

func TestMiscSEVWorkloadChild(t *testing.T) {
	test.MiscSEVWorkload(t)
}
