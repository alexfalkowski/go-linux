//go:build linux

package cgroup_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/alexfalkowski/go-linux/v2/internal/testenv"
	"github.com/stretchr/testify/require"
)

func TestParseDmemCapacityPreservesRegionKeysAndUnsignedCounts(t *testing.T) {
	data := []byte("drm/0000:03:00.0/vram0 8589934592\ndrm/0000:04:00.0/vram0 0\nfuture/pool 18446744073709551615\n")

	capacity, err := cgroup.ParseDmemCapacity(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.DmemRegion]uint64{
		"drm/0000:03:00.0/vram0": 8589934592,
		"drm/0000:04:00.0/vram0": 0,
		"future/pool":            18446744073709551615,
	}, capacity)
}

func TestParseDmemValuesPreservesMaxAndUnknownRegions(t *testing.T) {
	data := []byte("drm/0000:03:00.0/vram0 1073741824\ndrm/0000:03:00.0/stolen max\nfuture/pool 0\n")

	values, err := cgroup.ParseDmemValues(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.DmemRegion]cgroup.Limit{
		"drm/0000:03:00.0/vram0":  1073741824,
		"drm/0000:03:00.0/stolen": cgroup.Max,
		"future/pool":             0,
	}, values)
}

func TestDmemParsersAcceptEmptySnapshots(t *testing.T) {
	capacity, err := cgroup.ParseDmemCapacity(nil)
	require.NoError(t, err)
	require.Empty(t, capacity)

	values, err := cgroup.ParseDmemValues(nil)
	require.NoError(t, err)
	require.Empty(t, values)
}

func TestDmemParsersRejectMalformedRecordsWithoutPartialResults(t *testing.T) {
	for _, scenario := range []struct{ name, line string }{
		{name: "duplicate", line: "drm/device/vram0 2"},
		{name: "missing value", line: "other/pool"},
		{name: "extra field", line: "other/pool 1 extra"},
		{name: "negative", line: "other/pool -1"},
		{name: "hexadecimal", line: "other/pool 0x1"},
		{name: "overflow", line: "other/pool 18446744073709551616"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			data := []byte("drm/device/vram0 1\n" + scenario.line + "\n")

			capacity, err := cgroup.ParseDmemCapacity(data)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, capacity)

			values, err := cgroup.ParseDmemValues(data)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, values)
		})
	}
}

func TestParseDmemCapacityRejectsMax(t *testing.T) {
	_, err := cgroup.ParseDmemCapacity([]byte("drm/device/vram0 max\n"))
	require.ErrorIs(t, err, os.ErrInvalid)
}

func TestSetDmemMaxRejectsInvalidRegionKeys(t *testing.T) {
	var group cgroup.Group
	for _, region := range []cgroup.DmemRegion{"", ".", "/drm/vram", "drm/../vram", "drm//vram", "drm/vram 0", "drm/vram\nother", "drm/vram\x00"} {
		err := group.SetDmemMax(region, 0)
		require.ErrorIs(t, err, os.ErrInvalid, "region %q", region)
		var pathError *os.PathError
		require.ErrorAs(t, err, &pathError)
		require.Equal(t, "write", pathError.Op, "reject region %q before opening the control file", region)
	}
}

func TestSetDmemMaxRejectsInvalidLimit(t *testing.T) {
	var group cgroup.Group

	err := group.SetDmemMax("drm/device/vram0", -2)
	require.ErrorIs(t, err, os.ErrInvalid)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "write", pathError.Op, "reject the limit before opening the control file")
}

func TestDmemFilesFollowDelegation(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "workload")
	const absent cgroup.DmemRegion = "go-linux/unregistered"

	_, err := leaf.DmemCurrent()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorIs(t, leaf.SetDmemMax(absent, 0), os.ErrNotExist)

	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Dmem}, nil))
	current := test.Value(t, leaf.DmemCurrent)
	limits := test.Value(t, leaf.DmemMax)
	require.Len(t, limits, len(current))
	for region, used := range current {
		require.Zero(t, used, "empty workload usage for %s", region)
		require.Equal(t, cgroup.Max, limits[region], "default cap for %s", region)
	}
	_, err = leaf.DmemCapacity()
	require.ErrorIs(t, err, os.ErrNotExist, "capacity belongs to the real hierarchy root")
}

func TestSetDmemMaxReportsUnregisteredRegion(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.Dmem)
	const region cgroup.DmemRegion = "go-linux/unregistered"

	require.NotContains(t, test.Value(t, leaf.DmemMax), region)
	require.ErrorIs(t, leaf.SetDmemMax(region, 0), test.ErrInvalidArgument)
}

func TestSetDmemMaxPreservesWritePermissionError(t *testing.T) {
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Dmem}, nil))
	leaf := test.CgroupChild(t, parent, "workload")

	t.Run("without DAC override", func(t *testing.T) {
		test.MakeCgroupControlReadOnly(t, filepath.Join(path, "workload", "dmem.max"))

		require.ErrorIs(t, leaf.SetDmemMax("go-linux/unregistered", 0), test.ErrPermissionDenied)
	})
}

func TestDmemPeakFollowsKernelFileAvailability(t *testing.T) {
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Dmem}, nil))
	leaf := test.CgroupChild(t, parent, "workload")

	_, nativeErr := test.ReadCgroupControl(filepath.Join(path, "workload"), "dmem.peak")
	peak, err := leaf.DmemPeak()
	if nativeErr != nil {
		require.ErrorIs(t, nativeErr, os.ErrNotExist)
		require.ErrorIs(t, err, os.ErrNotExist)
		require.Nil(t, peak)
		return
	}
	require.NoError(t, err)
	require.Equal(t, test.Value(t, leaf.DmemCurrent), peak, "idle groups have zero peak usage")
}

func TestDmemConfiguredLimitRoundTrips(t *testing.T) {
	test.RequireDmemFixture(t)
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Dmem}, nil))
	leaf := test.CgroupChild(t, parent, "workload")
	const region = testenv.DmemFixtureRegion

	require.NoError(t, leaf.SetDmemMax(region, 8193))
	raw, err := test.ReadCgroupControl(filepath.Join(path, "workload"), "dmem.max")
	require.NoError(t, err)
	require.Contains(t, string(raw), string(region)+" 8193\n", "limits use bytes without host-page rounding")
	require.Equal(t, cgroup.Limit(8193), test.Value(t, leaf.DmemMax)[region])

	require.NoError(t, leaf.SetDmemMax(region, cgroup.Max))
	require.Equal(t, cgroup.Max, test.Value(t, leaf.DmemMax)[region])
}

func TestDmemConfiguredProtectionSettingsAreIndependent(t *testing.T) {
	test.RequireDmemFixture(t)
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.Dmem}, nil))
	leaf := test.CgroupChild(t, parent, "workload")
	const region = testenv.DmemFixtureRegion

	require.NoError(t, leaf.SetDmemMin(region, 2048))
	require.NoError(t, leaf.SetDmemLow(region, cgroup.Max))
	raw, err := test.ReadCgroupControl(filepath.Join(path, "workload"), "dmem.min")
	require.NoError(t, err)
	require.Contains(t, string(raw), string(region)+" 2048\n")
	require.Equal(t, cgroup.Limit(2048), test.Value(t, leaf.DmemMin)[region])
	require.Equal(t, cgroup.Max, test.Value(t, leaf.DmemLow)[region])

	require.NoError(t, leaf.SetDmemLow(region, 0))
	low, present := test.Value(t, leaf.DmemLow)[region]
	require.True(t, present)
	require.Zero(t, low)
	require.Equal(t, cgroup.Limit(2048), test.Value(t, leaf.DmemMin)[region])
}

func TestDmemAncestorLimitRefusesAndAccountsForCharges(t *testing.T) {
	test.RequireDmemFixture(t)
	limiter := test.CgroupWithController(t, cgroup.Dmem)
	require.NoError(t, limiter.SetControllers([]cgroup.Controller{cgroup.Dmem}, nil))
	leaf := test.CgroupChild(t, limiter, "workload")
	const region = testenv.DmemFixtureRegion
	require.NoError(t, limiter.SetDmemMax(region, testenv.DmemFixtureCharge))
	ctx, command := test.Command(t, "TestDmemWorkloadChild", "--", "dmem-workload")
	input, output := test.StartCgroupWorkloadWithOutput(t, command)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.Equal(t, byte(2), test.ChildMarker(t, output), "a second charge reached the ancestor limit")
	require.Equal(t, cgroup.Limit(testenv.DmemFixtureCharge), test.Value(t, leaf.DmemCurrent)[region])
	require.Equal(t, cgroup.Limit(testenv.DmemFixtureCharge), test.Value(t, limiter.DmemCurrent)[region])

	require.NoError(t, input.Close())
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())
	current, present := test.Value(t, limiter.DmemCurrent)[region]
	require.True(t, present)
	require.Zero(t, current, "closing the fixture releases the charge")
}

func TestDmemWorkloadChild(t *testing.T) {
	test.DmemWorkloadChild(t)
}
