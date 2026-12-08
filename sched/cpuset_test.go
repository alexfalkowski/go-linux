//go:build linux

package sched_test

import (
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/sched"
	"github.com/stretchr/testify/require"
)

func TestCPUSetRepresentsSparseIDs(t *testing.T) {
	set, err := sched.NewCPUSet(65535, 64, 0, 1024, 63, 64)
	require.NoError(t, err)

	require.Equal(t, []int{0, 63, 64, 1024, 65535}, set.CPUs())
	require.Equal(t, 5, set.Count())
	require.True(t, set.Contains(65535))
	require.False(t, set.Contains(1023))
}

func TestCPUSetOwnsItsIDs(t *testing.T) {
	cpus := []int{7, 2}
	set, err := sched.NewCPUSet(cpus...)
	require.NoError(t, err)
	require.Equal(t, []int{7, 2}, cpus)

	cpus[0] = 3
	list := set.CPUs()
	list[0] = 5

	require.Equal(t, []int{2, 7}, set.CPUs())
}

func TestNewCPUSetRejectsOutOfRangeIDs(t *testing.T) {
	for _, scenario := range []struct {
		name string
		cpu  int
	}{
		{name: "negative", cpu: -1},
		{name: "above limit", cpu: 65536},
		{name: "largest int", cpu: math.MaxInt},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			set, err := sched.NewCPUSet(0, scenario.cpu)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Zero(t, set)
		})
	}
}
