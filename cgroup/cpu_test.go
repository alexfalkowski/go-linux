//go:build linux

package cgroup_test

import (
	"io"
	"os"
	"testing"
	"time"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestCPUUtilizationDecodesKernelPercentages(t *testing.T) {
	for _, scenario := range []struct {
		name, text, encoded string
		want                cgroup.CPUUtilization
	}{
		{name: "integer percent", text: "0", encoded: "0.00", want: 0},
		{name: "single decimal", text: "12.5", encoded: "12.50", want: 1250},
		{name: "fractional near full capacity", text: "99.95\n", encoded: "99.95", want: 9995},
		{name: "numeric full capacity", text: "100.00", encoded: "max", want: cgroup.CPUUtilizationMax},
		{name: "native max", text: "max\n", encoded: "max", want: cgroup.CPUUtilizationMax},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var value cgroup.CPUUtilization
			require.NoError(t, value.UnmarshalText([]byte(scenario.text)))
			require.Equal(t, scenario.want, value)

			text, err := value.MarshalText()
			require.NoError(t, err)
			require.Equal(t, scenario.encoded, string(text))
		})
	}
}

func TestCPUUtilizationRejectsInvalidPercentagesWithoutChangingReceiver(t *testing.T) {
	for _, input := range []string{"", "-1", "1.", "1.001", "100.01", "1e1", "12%", "18446744073709551616"} {
		t.Run(input, func(t *testing.T) {
			value := cgroup.CPUUtilization(2500)

			err := value.UnmarshalText([]byte(input))
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Equal(t, cgroup.CPUUtilization(2500), value)
		})
	}
}

func TestCPUMaxBurstPreservesKernelQuotaRejection(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.CPU)
	quota := cgroup.CPUBandwidth{Quota: 20 * time.Millisecond, Period: 100 * time.Millisecond}
	require.NoError(t, leaf.SetCPUMax(quota))

	require.NoError(t, leaf.SetCPUMaxBurst(3500*time.Microsecond))
	require.Equal(t, 3500*time.Microsecond, test.Value(t, leaf.CPUMaxBurst))
	require.Equal(t, quota, test.Value(t, leaf.CPUMax))

	err := leaf.SetCPUMaxBurst(21 * time.Millisecond)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.ErrorIs(t, pathError.Err, test.ErrInvalidArgument)
	require.Equal(t, 3500*time.Microsecond, test.Value(t, leaf.CPUMaxBurst), "a rejected write retains the previous burst")

	require.NoError(t, leaf.SetCPUMaxBurst(0))
	require.Zero(t, test.Value(t, leaf.CPUMaxBurst))
}

func TestCPUMaxBurstRejectsFractionalMicroseconds(t *testing.T) {
	var group cgroup.Group

	err := group.SetCPUMaxBurst(time.Microsecond + 1)
	require.ErrorIs(t, err, os.ErrInvalid)
	var pathError *os.PathError
	require.ErrorAs(t, err, &pathError)
	require.Equal(t, "write", pathError.Op, "validation precedes opening the file")
}

func TestCPUWeightNiceChangesGroupWeight(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.CPU)
	before := test.Value(t, leaf.CPUWeight)

	require.NoError(t, leaf.SetCPUWeightNice(-5))
	require.Equal(t, -5, test.Value(t, leaf.CPUWeightNice))
	require.Greater(t, test.Value(t, leaf.CPUWeight), before)
}

func TestCPUIdleChangesEffectiveGroupWeight(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.CPU)
	normalWeight := test.Value(t, leaf.CPUWeight)

	require.NoError(t, leaf.SetCPUIdle(cgroup.CPUIdleEnabled))
	require.Equal(t, cgroup.CPUIdleEnabled, test.Value(t, leaf.CPUIdle))
	require.Less(t, test.Value(t, leaf.CPUWeight), normalWeight, "idle mode reduces the initial weight")

	require.NoError(t, leaf.SetCPUIdle(cgroup.CPUIdleDisabled))
	require.Equal(t, cgroup.CPUIdleDisabled, test.Value(t, leaf.CPUIdle))
	require.Equal(t, normalWeight, test.Value(t, leaf.CPUWeight), "normal scheduling restores the default weight")
}

func TestCPUUClampReadsRequestedValuesAndKernelRounding(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.CPU)

	require.NoError(t, leaf.SetCPUUClampMax(4000))
	require.NoError(t, leaf.SetCPUUClampMin(5125))
	require.Equal(t, cgroup.CPUUtilization(4000), test.Value(t, leaf.CPUUClampMax))
	require.Equal(t, cgroup.CPUUtilization(5125), test.Value(t, leaf.CPUUClampMin), "readback preserves the minimum request")

	require.NoError(t, leaf.SetCPUUClampMax(9999))
	require.Equal(t, cgroup.CPUUtilizationMax, test.Value(t, leaf.CPUUClampMax), "Linux rounds the request to full capacity")
}

func TestCPUStatLocalReportsLeafThrottleTime(t *testing.T) {
	leaf := test.CgroupWithController(t, cgroup.CPU)
	require.NoError(t, leaf.SetCPUMax(cgroup.CPUBandwidth{Quota: 10 * time.Millisecond, Period: 50 * time.Millisecond}))
	before := test.Value(t, leaf.CPUStatLocal)
	require.Contains(t, before, "throttled_usec")
	ctx, command := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	input := test.StartCgroupWorkload(t, command)
	require.NoError(t, leaf.AddProcess(command.Process.Pid))

	_, err := io.WriteString(input, "\n")
	require.NoError(t, err)
	require.NoError(t, command.Wait())
	require.NoError(t, ctx.Err())

	after := test.Value(t, leaf.CPUStatLocal)
	require.Greater(t, after["throttled_usec"], before["throttled_usec"])
	require.NotContains(t, after, "usage_usec", "general CPU usage belongs to cpu.stat")
}

func TestCPUStatLocalKeepsDisabledControllerCountersAbsent(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "without-cpu")

	counters, err := leaf.CPUStatLocal()
	require.NoError(t, err)
	require.Nil(t, counters)
}
