//go:build linux

package cgroup_test

import (
	"context"
	"io"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestParseIOMaxRetainsDeviceLimits(t *testing.T) {
	data := []byte("8:1 wiops=20 rbps=max wbps=18446744073709551614 riops=4294967294\n259:16 rbps=5 wbps=max riops=max wiops=max\n")

	limits, err := cgroup.ParseIOMax(data)

	require.NoError(t, err)
	require.Equal(t, map[cgroup.Device]cgroup.IOLimits{
		{Major: 8, Minor: 1}:    {ReadBPS: cgroup.UnlimitedIORate, WriteBPS: math.MaxUint64 - 1, ReadIOPS: math.MaxUint32 - 1, WriteIOPS: 20},
		{Major: 259, Minor: 16}: {ReadBPS: 5, WriteBPS: cgroup.UnlimitedIORate, ReadIOPS: cgroup.UnlimitedIORate, WriteIOPS: cgroup.UnlimitedIORate},
	}, limits)
}

func TestParseIOMaxRejectsInvalidDeviceOrRates(t *testing.T) {
	for _, record := range []string{
		"1:3 rbps=0 wbps=max riops=max wiops=max",
		"1:3 rbps=1 wbps=max riops=4294967295 wiops=max",
		"1:3 rbps=1 wbps=max riops=max riops=1",
		"1:3 rbps=1 wbps=max riops=max",
		"4096:3 rbps=1 wbps=max riops=max wiops=max",
		"1:1048576 rbps=1 wbps=max riops=max wiops=max",
		"1:2 rbps=2 wbps=max riops=max wiops=max",
	} {
		t.Run(record, func(t *testing.T) {
			limits, err := cgroup.ParseIOMax([]byte("1:2 rbps=1 wbps=max riops=max wiops=max\n" + record))

			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, limits)
		})
	}
}

func TestParseIOWeightsRetainsDefaultAndOverrides(t *testing.T) {
	weights, err := cgroup.ParseIOWeights([]byte("default 100\n259:0 5\n8:0 10000\n"))

	require.NoError(t, err)
	require.Equal(t, cgroup.IOWeights{Default: 100, Devices: map[cgroup.Device]cgroup.IOWeight{
		{Major: 259}: 5,
		{Major: 8}:   10000,
	}}, weights)
}

func TestParseIOWeightsRejectsInvalidSnapshots(t *testing.T) {
	for _, data := range []string{"8:0 200\n", "default 0\n", "default 10001\n", "default 100\ndefault 10\n", "default 100\n8:0 1\n8:0 5\n"} {
		weights, err := cgroup.ParseIOWeights([]byte(data))

		require.ErrorIs(t, err, os.ErrInvalid, "%q", data)
		require.Equal(t, cgroup.IOWeights{}, weights)
	}
}

func TestParseIOStatRetainsStandardAndPolicyCounters(t *testing.T) {
	data := []byte("8:0 rbytes=9223372036854775808 wbytes=2 rios=3 wios=4 dbytes=5 dios=6 cost.vrate=99.91 cost.usage=7\n259:0 cost.usage=9\n259:1 \n")

	stats, err := cgroup.ParseIOStat(data)

	require.NoError(t, err)
	require.Equal(t, map[cgroup.Device]cgroup.IOStat{
		{Major: 8}: {
			ReadBytes: 1 << 63, WriteBytes: 2, ReadIOs: 3, WriteIOs: 4, DiscardBytes: 5, DiscardIOs: 6,
			Other: map[string]string{"cost.vrate": "99.91", "cost.usage": "7"},
		},
		{Major: 259}:           {Other: map[string]string{"cost.usage": "9"}},
		{Major: 259, Minor: 1}: {},
	}, stats)
}

func TestParseIOStatRejectsInvalidSnapshots(t *testing.T) {
	for _, record := range []string{"8", "8:1 rbytes=-1", "8:1 wios=1 wios=2", "8:1 future=", "8:0 rbytes=4"} {
		stats, err := cgroup.ParseIOStat([]byte("8:0 rbytes=1\n" + record))

		require.ErrorIs(t, err, os.ErrInvalid, "%q", record)
		require.Nil(t, stats)
	}
}

func TestIOControllerRequiresParentEnablement(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	group := test.CgroupChild(t, parent, "worker")

	_, err := group.IOMax()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.IO}, nil))

	require.Empty(t, test.Value(t, group.IOMax))
	require.Empty(t, test.Value(t, group.IOStat))
}

func TestIOWeightRoundTrips(t *testing.T) {
	group := test.CgroupWithController(t, cgroup.IO)
	require.Equal(t, cgroup.IOWeight(100), test.Value(t, group.IOWeights).Default)

	require.NoError(t, group.SetIOWeight(850))

	require.Equal(t, cgroup.IOWeight(850), test.Value(t, group.IOWeights).Default)
}

func TestIOMaxUpdatesOnlyNamedLimits(t *testing.T) {
	_, device := test.CgroupIOFixture(t)
	group := test.CgroupWithController(t, cgroup.IO)
	unlimited := cgroup.UnlimitedIORate
	require.NoError(t, group.SetIOMax(device, cgroup.IOLimits{ReadBPS: 2 << 20, WriteIOPS: 500}))

	require.NoError(t, group.SetIOMax(device, cgroup.IOLimits{ReadBPS: unlimited, ReadIOPS: 100}))

	require.Equal(t, cgroup.IOLimits{ReadBPS: unlimited, WriteBPS: unlimited, ReadIOPS: 100, WriteIOPS: 500}, test.Value(t, group.IOMax)[device])

	require.NoError(t, group.SetIOMax(device, cgroup.IOLimits{ReadIOPS: unlimited, WriteIOPS: unlimited}))

	require.NotContains(t, test.Value(t, group.IOMax), device, "Linux omits fully unlimited devices")
}

func TestDeviceIOWeightCanInheritGroupDefault(t *testing.T) {
	_, device := test.CgroupIOFixture(t)
	group := test.CgroupWithController(t, cgroup.IO)
	require.NoError(t, group.SetDeviceIOWeight(device, 500))

	require.NoError(t, group.SetIOWeight(300))

	require.Equal(t, cgroup.IOWeights{Default: 300, Devices: map[cgroup.Device]cgroup.IOWeight{device: 500}}, test.Value(t, group.IOWeights))

	require.NoError(t, group.SetDeviceIOWeight(device, cgroup.InheritIOWeight))

	require.NotContains(t, test.Value(t, group.IOWeights).Devices, device)
}

func TestIOMaxThrottlesAndAccountsDirectReads(t *testing.T) {
	path, device := test.CgroupIOFixture(t)
	group := test.CgroupWithController(t, cgroup.IO)
	require.NoError(t, group.SetIOMax(device, cgroup.IOLimits{ReadBPS: 1 << 20}))
	before := test.Value(t, group.IOStat)[device]

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-c",
		`printf '\001'; read -r start; exec dd if="$1" iflag=direct,fullblock of=/dev/null bs=128K count=32 status=none`, "cgroup-reader", path)
	input := test.StartCgroupWorkload(t, command)
	require.NoError(t, group.AddProcess(command.Process.Pid))

	started := time.Now()
	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())

	require.GreaterOrEqual(t, time.Since(started), 3*time.Second, "reading 4 MiB at 1 MiB/s must be throttled")
	after := test.Value(t, group.IOStat)[device]
	require.GreaterOrEqual(t, after.ReadBytes, before.ReadBytes+(4<<20), "the fixture reads must be charged to the migrated workload")
	require.Greater(t, after.ReadIOs, before.ReadIOs)
}

func TestIOSettersRejectInvalidUpdates(t *testing.T) {
	group := new(cgroup.Group)
	device := cgroup.Device{Major: 8}

	require.ErrorIs(t, group.SetIOMax(device, cgroup.IOLimits{}), os.ErrInvalid)
	require.ErrorIs(t, group.SetIOMax(device, cgroup.IOLimits{ReadIOPS: math.MaxUint32}), os.ErrInvalid)
	require.ErrorIs(t, group.SetIOMax(cgroup.Device{Major: 4096}, cgroup.IOLimits{ReadBPS: 1}), os.ErrInvalid)
	require.ErrorIs(t, group.SetIOWeight(cgroup.InheritIOWeight), os.ErrInvalid)
	require.ErrorIs(t, group.SetDeviceIOWeight(device, 10001), os.ErrInvalid)
}
