//go:build linux

package cgroup_test

import (
	"errors"
	"io"
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v2/cgroup"
	"github.com/alexfalkowski/go-linux/v2/internal/test"
	"github.com/stretchr/testify/require"
)

func TestParsePressureRetainsStallClassesAndExtensions(t *testing.T) {
	text := "full total=18446744073709551615 avg300=3.21 extra=429.5 avg10=0.25 avg60=1.50\n" +
		"some avg10=100.00 avg60=20.01 avg300=5.00 total=300\n" +
		"future avg10=0.00 avg60=0.00 avg300=0.00 total=200\n"

	stats, err := cgroup.ParsePressure([]byte(text))
	require.NoError(t, err)
	require.Equal(t, map[string]cgroup.PressureStall{
		"full": {
			Avg10: 0.25, Avg60: 1.50, Avg300: 3.21, TotalMicroseconds: math.MaxUint64,
			Other: map[string]string{"extra": "429.5"},
		},
		"some":   {Avg10: 100, Avg60: 20.01, Avg300: 5, TotalMicroseconds: 300, Other: map[string]string{}},
		"future": {TotalMicroseconds: 200, Other: map[string]string{}},
	}, stats)
}

func TestParsePressurePreservesMissingStallClass(t *testing.T) {
	stats, err := cgroup.ParsePressure([]byte("full avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"))
	require.NoError(t, err)
	require.Contains(t, stats, "full")
	require.NotContains(t, stats, "some")
}

func TestParsePressureRejectsMalformedSnapshots(t *testing.T) {
	const row = "some avg10=1.00 avg60=0.00 avg300=42.00 total=300"
	for _, scenario := range []struct {
		name, text string
	}{
		{name: "empty"},
		{name: "duplicate class", text: row + "\n" + row},
		{name: "duplicate field", text: row + " total=500"},
		{name: "malformed field", text: row + " other"},
		{name: "empty extension", text: row + " other="},
		{name: "required average absent", text: "full avg10=0.00 avg300=0.00 total=0"},
		{name: "average above 100", text: "full avg10=0.00 avg60=100.01 avg300=0.00 total=1"},
		{name: "nondecimal average", text: "full avg10=0.00 avg60=NaN avg300=0.00 total=1"},
		{name: "total overflows", text: "full avg10=0.00 avg60=0.00 avg300=0.00 total=18446744073709551616"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			stats, err := cgroup.ParsePressure([]byte(scenario.text))
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, stats)
		})
	}
}

func TestCPUPressureAccountsRunnableTasksSharingOneCPU(t *testing.T) {
	leaf := test.DelegatedCgroup(t)
	effective := test.Value(t, leaf.EffectiveCPUs)
	require.NotEmpty(t, effective)
	cpu := effective[0].First
	require.NoError(t, leaf.SetCPUs(cgroup.IDSet{{First: cpu, Last: cpu}}))
	before := test.Value(t, leaf.CPUPressure)
	require.Contains(t, before, "some")
	firstCtx, first := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	firstInput := test.StartCgroupWorkload(t, first)
	secondCtx, second := test.Command(t, "TestCgroupWorkloadChild", "--", "cgroup-cpu")
	secondInput := test.StartCgroupWorkload(t, second)
	require.NoError(t, leaf.AddProcess(first.Process.Pid))
	require.NoError(t, leaf.AddProcess(second.Process.Pid))

	_, err := io.WriteString(firstInput, "\n")
	require.NoError(t, err)
	_, err = io.WriteString(secondInput, "\n")
	require.NoError(t, err)
	require.NoError(t, first.Wait())
	require.NoError(t, firstCtx.Err())
	require.NoError(t, second.Wait())
	require.NoError(t, secondCtx.Err())

	after := test.Value(t, leaf.CPUPressure)
	require.Greater(t, after["some"].TotalMicroseconds, before["some"].TotalMicroseconds)
}

func TestMemoryPressureReadsDelegatedSnapshot(t *testing.T) {
	leaf := test.DelegatedCgroup(t)

	stats, err := leaf.MemoryPressure()
	require.NoError(t, err)
	require.Contains(t, stats, "some")
	require.Contains(t, stats, "full")
}

func TestIOPressureReadsDelegatedSnapshot(t *testing.T) {
	leaf := test.DelegatedCgroup(t)

	stats, err := leaf.IOPressure()
	require.NoError(t, err)
	require.Contains(t, stats, "some")
	require.Contains(t, stats, "full")
}

func TestIRQPressurePreservesKernelAvailability(t *testing.T) {
	leaf, path := test.DelegatedCgroupWithPath(t)
	_, nativeErr := test.ReadCgroupControl(path, "irq.pressure")

	stats, err := leaf.IRQPressure()
	switch {
	case errors.Is(nativeErr, test.ErrNotExist):
		require.ErrorIs(t, err, test.ErrNotExist)
		require.Nil(t, stats)
	case errors.Is(nativeErr, test.ErrNotSupported):
		require.ErrorIs(t, err, test.ErrNotSupported)
		require.Nil(t, stats)
	default:
		require.NoError(t, nativeErr)
		require.NoError(t, err)
		require.Contains(t, stats, "full")
		require.NotContains(t, stats, "some")
	}
}
