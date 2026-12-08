//go:build linux

package cgroup_test

import (
	"math"
	"os"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestIDSetNormalizesSparseRangesWithoutExpanding(t *testing.T) {
	var ids cgroup.IDSet
	require.NoError(t, ids.UnmarshalText([]byte("9-12,3,2-4,11-20,4294967295\n")))
	require.Equal(t, cgroup.IDSet{{First: 2, Last: 4}, {First: 9, Last: 20}, {First: math.MaxUint32, Last: math.MaxUint32}}, ids)

	input := cgroup.IDSet{{First: 9, Last: 20}, {First: 2, Last: 4}, {First: 5, Last: 5}}
	original := append(cgroup.IDSet(nil), input...)
	text, err := input.MarshalText()

	require.NoError(t, err)
	require.Equal(t, "2-5,9-20", string(text))
	require.Equal(t, original, input, "encoding must leave caller-owned ranges in place")
}

func TestIDSetRejectsMalformedListsWithoutChangingReceiver(t *testing.T) {
	for _, text := range []string{"1,", ",1", "2--3", "4-3", "+1", "1, 2", "4294967296"} {
		t.Run(text, func(t *testing.T) {
			original := cgroup.IDSet{{First: 8, Last: 9}}
			ids := original

			require.ErrorIs(t, ids.UnmarshalText([]byte(text)), os.ErrInvalid)
			require.Equal(t, original, ids)
		})
	}
}

func TestPartitionStateRetainsKernelDiagnostic(t *testing.T) {
	for _, scenario := range []struct {
		text string
		want cgroup.PartitionState
	}{
		{text: "member\n", want: cgroup.PartitionState{Mode: cgroup.PartitionMember}},
		{text: "isolated invalid\n", want: cgroup.PartitionState{Mode: cgroup.PartitionIsolated, Invalid: true}},
		{
			text: "root invalid (Parent is an invalid partition root)\n",
			want: cgroup.PartitionState{Mode: cgroup.PartitionRoot, Invalid: true, Reason: "Parent is an invalid partition root"},
		},
		{text: "future\n", want: cgroup.PartitionState{Mode: "future"}},
	} {
		var state cgroup.PartitionState

		require.NoError(t, state.UnmarshalText([]byte(scenario.text)))
		require.Equal(t, scenario.want, state)
	}
}

func TestCPUSetConstrainsProcessAndClearsToInheritance(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.CPUSet}, nil))
	group := test.CgroupChild(t, parent, "worker")
	parentCPUs := test.Value(t, parent.EffectiveCPUs)
	require.NotEmpty(t, parentCPUs)
	cpu := parentCPUs[0].First
	request := cgroup.IDSet{{First: cpu, Last: cpu}}
	worker, _ := test.Child(t)

	require.Empty(t, test.Value(t, group.CPUs))
	require.Equal(t, parentCPUs, test.Value(t, group.EffectiveCPUs))
	require.NoError(t, group.SetCPUs(request))
	require.NoError(t, group.AddProcess(worker.Pid))

	require.Equal(t, request, test.Value(t, group.CPUs))
	require.Equal(t, request, test.Value(t, group.EffectiveCPUs))
	require.Equal(t, request, test.CgroupAllowedIDs(t, worker.Pid, "Cpus_allowed_list"))

	require.NoError(t, group.SetCPUs(nil))

	require.Empty(t, test.Value(t, group.CPUs))
	require.Equal(t, parentCPUs, test.Value(t, group.EffectiveCPUs))
}

func TestMemoryNodeSetConstrainsProcessAndClearsToInheritance(t *testing.T) {
	group := test.CgroupWithController(t, cgroup.CPUSet)
	inherited := test.Value(t, group.EffectiveMemoryNodes)
	require.NotEmpty(t, inherited)
	node := inherited[0].First
	request := cgroup.IDSet{{First: node, Last: node}}

	require.NoError(t, group.SetMemoryNodes(request))
	worker, _ := test.Child(t)
	require.NoError(t, group.AddProcess(worker.Pid))

	require.Equal(t, request, test.Value(t, group.MemoryNodes))
	require.Equal(t, request, test.Value(t, group.EffectiveMemoryNodes))
	require.Equal(t, request, test.CgroupAllowedIDs(t, worker.Pid, "Mems_allowed_list"))

	require.NoError(t, group.SetMemoryNodes(nil))

	require.Empty(t, test.Value(t, group.MemoryNodes))
	require.Equal(t, inherited, test.Value(t, group.EffectiveMemoryNodes))
}

func TestPartitionWithoutExclusiveCPUsIsInvalid(t *testing.T) {
	group := test.CgroupWithController(t, cgroup.CPUSet)
	require.NoError(t, group.SetExclusiveCPUs(nil))
	require.Empty(t, test.Value(t, group.ExclusiveCPUs))
	require.Empty(t, test.Value(t, group.EffectiveExclusiveCPUs))

	require.Equal(t, cgroup.PartitionState{Mode: cgroup.PartitionMember}, test.Value(t, group.Partition))
	for _, mode := range []cgroup.PartitionMode{cgroup.PartitionRoot, cgroup.PartitionIsolated} {
		require.NoError(t, group.SetPartition(mode))

		state := test.Value(t, group.Partition)
		require.Equal(t, mode, state.Mode)
		require.True(t, state.Invalid, "a partition root requires exclusive CPUs")
		require.NotEmpty(t, state.Reason)

		require.NoError(t, group.SetPartition(cgroup.PartitionMember))
		require.Equal(t, cgroup.PartitionState{Mode: cgroup.PartitionMember}, test.Value(t, group.Partition))
	}
}

func TestCPUSetRejectsInvalidMutationBeforeOpeningControl(t *testing.T) {
	group := new(cgroup.Group)

	require.ErrorIs(t, group.SetCPUs(cgroup.IDSet{{First: 2, Last: 1}}), os.ErrInvalid)
	require.ErrorIs(t, group.SetPartition("root invalid"), os.ErrInvalid)
}
