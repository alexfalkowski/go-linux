//go:build linux

package cgroup_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexfalkowski/go-linux/v7/cgroup"
	"github.com/alexfalkowski/go-linux/v7/internal/test"
	"github.com/stretchr/testify/require"
)

func TestParseRDMAMaxPreservesDevicesAndResources(t *testing.T) {
	data := []byte("rxe-a.0 hca_handle=max hca_object=0 future_limit=2147483648 \nmlx5_2 hca_handle=2147483646 hca_object=5 \n")

	limits, err := cgroup.ParseRDMAMax(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.RDMADevice]map[cgroup.RDMAResource]cgroup.Limit{
		"rxe-a.0": {cgroup.HCAHandle: cgroup.Max, cgroup.HCAObject: 0, "future_limit": 2147483648},
		"mlx5_2":  {cgroup.HCAHandle: 2147483646, cgroup.HCAObject: 5},
	}, limits)
}

func TestParseRDMACurrentPreservesDevicesAndResources(t *testing.T) {
	data := []byte("rxe-a.0 hca_handle=0 hca_object=max future_counter=18446744073709551615 \nmlx5_2 hca_handle=3 hca_object=20 \n")

	usage, err := cgroup.ParseRDMACurrent(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.RDMADevice]map[cgroup.RDMAResource]uint64{
		"rxe-a.0": {cgroup.HCAHandle: 0, cgroup.HCAObject: 2147483647, "future_counter": 18446744073709551615},
		"mlx5_2":  {cgroup.HCAHandle: 3, cgroup.HCAObject: 20},
	}, usage)
}

func TestRDMAParsersDistinguishDevicesWithTheSameName(t *testing.T) {
	data := []byte("rxe0 index=0 hca_handle=1\nrxe0 index=4294967295 hca_handle=2\nmlx5_0 hca_handle=3\n")

	limits, err := cgroup.ParseRDMAMax(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.RDMADevice]map[cgroup.RDMAResource]cgroup.Limit{
		"rxe0 index=0":          {cgroup.HCAHandle: 1},
		"rxe0 index=4294967295": {cgroup.HCAHandle: 2},
		"mlx5_0":                {cgroup.HCAHandle: 3},
	}, limits)

	usage, err := cgroup.ParseRDMACurrent(data)
	require.NoError(t, err)
	require.Equal(t, map[cgroup.RDMADevice]map[cgroup.RDMAResource]uint64{
		"rxe0 index=0":          {cgroup.HCAHandle: 1},
		"rxe0 index=4294967295": {cgroup.HCAHandle: 2},
		"mlx5_0":                {cgroup.HCAHandle: 3},
	}, usage)
}

func TestParseRDMAAcceptsEmptySnapshots(t *testing.T) {
	limits, err := cgroup.ParseRDMAMax(nil)
	require.NoError(t, err)
	require.Empty(t, limits)

	usage, err := cgroup.ParseRDMACurrent(nil)
	require.NoError(t, err)
	require.Empty(t, usage)
}

func TestParseRDMARejectsMalformedRecords(t *testing.T) {
	for _, fixture := range []struct {
		name   string
		record string
	}{
		{name: "missing-fields", record: "rxe0"},
		{name: "repeated-resource", record: "rxe0 hca_handle=0 hca_handle=2"},
		{name: "repeated-device", record: "rxe0 hca_handle=0\nrxe0 hca_object=2"},
		{name: "repeated-indexed-device", record: "rxe0 index=3 hca_handle=0\nrxe0 index=3 hca_handle=2"},
		{name: "index-without-resources", record: "rxe0 index=5"},
		{name: "index-overflow", record: "rxe0 index=4294967296 hca_handle=1"},
		{name: "misplaced-index", record: "rxe0 hca_handle=1 index=3"},
		{name: "repeated-index", record: "rxe0 index=3 index=4 hca_handle=1"},
		{name: "invalid-device", record: "rxe\x00 hca_handle=0"},
		{name: "missing-key", record: "rxe0 =1"},
		{name: "missing-value", record: "rxe0 hca_handle="},
		{name: "negative-value", record: "rxe0 hca_handle=-1"},
		{name: "past-native-range", record: "rxe0 hca_object=2147483648"},
		{name: "overflow", record: "rxe0 future_counter=18446744073709551616"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			data := []byte("other hca_handle=0 hca_object=0\n" + fixture.record)

			limits, err := cgroup.ParseRDMAMax(data)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, limits)

			usage, err := cgroup.ParseRDMACurrent(data)
			require.ErrorIs(t, err, os.ErrInvalid)
			require.Nil(t, usage)
		})
	}
}

func TestSetRDMAMaxRejectsInvalidUpdates(t *testing.T) {
	for _, fixture := range []struct {
		name   string
		device cgroup.RDMADevice
		limits map[cgroup.RDMAResource]cgroup.Limit
	}{
		{name: "no-resources", device: "rxe0"},
		{name: "no-device", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "extra-record", device: "rxe0\nrxe1", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "path", device: "rxe/0", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "overlong-name", device: cgroup.RDMADevice(strings.Repeat("x", 64)), limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "empty-index", device: "rxe0 index=", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "index-overflow", device: "rxe0 index=4294967296", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "index-leading-zero", device: "rxe0 index=03", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "resource-in-selector", device: "rxe0 index=1 hca_handle=2", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}},
		{name: "negative", device: "rxe0", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: -2}},
		{name: "reserved-maximum", device: "rxe0", limits: map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAObject: 2147483647}},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			var group cgroup.Group
			err := group.SetRDMAMax(fixture.device, fixture.limits)
			require.ErrorIs(t, err, os.ErrInvalid)
			var pathError *os.PathError
			require.ErrorAs(t, err, &pathError)
			require.Equal(t, "write", pathError.Op, "reject the update before opening the control file")
		})
	}
}

func TestSetRDMAMaxAcceptsDeviceKeysFromSnapshot(t *testing.T) {
	limits, err := cgroup.ParseRDMAMax([]byte("rxe0 index=0 hca_handle=3\nrxe0 index=5 hca_handle=max\n"))
	require.NoError(t, err)
	group := test.CurrentCgroup(t)
	require.NoError(t, group.Close())

	for device, resources := range limits {
		require.ErrorIs(t, group.SetRDMAMax(device, resources), os.ErrClosed)
	}
}

func TestSetRDMAMaxRejectsUnknownResource(t *testing.T) {
	var group cgroup.Group
	err := group.SetRDMAMax("rxe0", map[cgroup.RDMAResource]cgroup.Limit{"future_limit": 1})
	require.ErrorIs(t, err, test.ErrNotSupported)
}

func TestRDMAReportsMissingControls(t *testing.T) {
	parent := test.DelegatedCgroup(t)
	leaf := test.CgroupChild(t, parent, "leaf")

	_, err := leaf.RDMACurrent()
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = leaf.RDMAMax()
	require.ErrorIs(t, err, os.ErrNotExist)
	require.ErrorIs(t, leaf.SetRDMAMax("rxe0", map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0}), os.ErrNotExist)
}

func TestSetRDMAMaxReportsMissingDevice(t *testing.T) {
	test.CgroupRDMAFixture(t)
	leaf := test.CgroupWithController(t, cgroup.RDMA)
	device := cgroup.RDMADevice(t.Name())
	limits, err := leaf.RDMAMax()
	require.NoError(t, err)
	require.NotContains(t, limits, device)

	err = leaf.SetRDMAMax(device, map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0})
	require.ErrorIs(t, err, test.ErrNoDevice)
}

func TestSetRDMAMaxPreservesWritePermissionError(t *testing.T) {
	device, _ := test.CgroupRDMAFixture(t)
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.RDMA}, nil))
	leaf := test.CgroupChild(t, parent, "workload")
	t.Run("write without DAC override", func(t *testing.T) {
		test.MakeCgroupControlReadOnly(t, filepath.Join(path, "workload", "rdma.max"))

		err := leaf.SetRDMAMax(device, map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0})
		require.ErrorIs(t, err, test.ErrPermissionDenied)
	})
}

func TestRDMAMaxUpdatesAndResetsOneDevice(t *testing.T) {
	device, _ := test.CgroupRDMAFixture(t)
	parent, path := test.DelegatedCgroupWithPath(t)
	require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.RDMA}, nil))
	leaf := test.CgroupChild(t, parent, "workload")
	before, err := leaf.RDMAMax()
	require.NoError(t, err)
	require.Equal(t, map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: cgroup.Max, cgroup.HCAObject: cgroup.Max}, before[device])

	require.NoError(t, leaf.SetRDMAMax(device, map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: 0, cgroup.HCAObject: 2147483646}))
	raw, err := test.ReadCgroupControl(filepath.Join(path, "workload"), "rdma.max")
	require.NoError(t, err)
	require.Contains(t, string(raw), string(device)+" hca_handle=0 hca_object=2147483646 ")

	require.NoError(t, leaf.SetRDMAMax(device, map[cgroup.RDMAResource]cgroup.Limit{cgroup.HCAHandle: cgroup.Max}))
	after, err := leaf.RDMAMax()
	require.NoError(t, err)
	before[device][cgroup.HCAObject] = 2147483646
	require.Equal(t, before, after, "resetting a cap preserves all omitted resources and devices")
}

func TestRDMALimitsRefuseNewCharges(t *testing.T) {
	device, file := test.CgroupRDMAFixture(t)
	// The child must be able to allocate using only the inherited fixture.
	t.Setenv("GO_LINUX_TEST_CGROUP_RDMA_DEVICE", "")
	for _, resource := range []cgroup.RDMAResource{cgroup.HCAHandle, cgroup.HCAObject} {
		t.Run(string(resource), func(t *testing.T) {
			parent := test.CgroupWithController(t, cgroup.RDMA)
			require.NoError(t, parent.SetControllers([]cgroup.Controller{cgroup.RDMA}, nil))
			leaf := test.CgroupChild(t, parent, "workload")
			require.NoError(t, parent.SetRDMAMax(device, map[cgroup.RDMAResource]cgroup.Limit{resource: 1}))
			ctx, command := test.Command(t, "TestRDMAWorkloadChild", "--", string(resource))
			command.ExtraFiles = []*os.File{file}
			input, output := test.StartCgroupWorkloadWithOutput(t, command)
			require.NoError(t, leaf.AddProcess(command.Process.Pid))

			_, err := io.WriteString(input, "\n")
			require.NoError(t, err)
			require.Equal(t, byte(2), test.ChildMarker(t, output), "the second allocation reached the ancestor's limit")
			charged := map[cgroup.RDMAResource]uint64{cgroup.HCAHandle: 1, cgroup.HCAObject: 1}
			usage, err := leaf.RDMACurrent()
			require.NoError(t, err)
			require.Equal(t, charged, usage[device], "only the successful allocations are charged")
			usage, err = parent.RDMACurrent()
			require.NoError(t, err)
			require.Equal(t, charged, usage[device], "usage includes charges made by descendants")

			require.NoError(t, input.Close())
			require.NoError(t, command.Wait())
			require.NoError(t, ctx.Err())
			usage, err = parent.RDMACurrent()
			require.NoError(t, err)
			require.Equal(t, map[cgroup.RDMAResource]uint64{cgroup.HCAHandle: 0, cgroup.HCAObject: 0}, usage[device], "closing the device releases both charges")
		})
	}
}

func TestRDMAWorkloadChild(t *testing.T) {
	test.RDMAWorkloadChild(t)
}
